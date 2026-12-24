package provider

import (
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/upwatchly/terraform-provider-upwatchly/internal/mockapi"
)

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"upwatchly": providerserver.NewProtocol6WithError(New("test")()),
}

func start(t *testing.T) *mockapi.Server {
	t.Helper()
	t.Parallel()
	server := mockapi.New()
	t.Cleanup(server.Close)
	return server
}

func config(server *mockapi.Server, body string) string {
	return fmt.Sprintf("provider \"upwatchly\" {\n  api_key  = \"test-key\"\n  base_url = %q\n}\n", server.URL) + body
}

func run(t *testing.T, steps ...resource.TestStep) {
	t.Helper()
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories, Steps: steps})
}

func attrs(name string, pairs ...string) resource.TestCheckFunc {
	var checks []resource.TestCheckFunc
	for i := 0; i < len(pairs); i += 2 {
		checks = append(checks, resource.TestCheckResourceAttr(name, pairs[i], pairs[i+1]))
	}
	return resource.ComposeAggregateTestCheckFunc(checks...)
}

func action(name string, kind plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, kind)}}
}

// Each step of a test also checks that the next plan is empty. The acceptance test creates the same resources for real,
// so the targets exist and the mail goes to a mailbox simulator.
const everything = `
resource "upwatchly_alert_recipient" "ops" {
  name        = "Operations %[1]s"
  channel     = "email"
  destination = "success+ops-%[1]s@simulator.amazonses.com"
}
resource "upwatchly_domain" "main" {
  domain_name         = "example.com"
  alert_recipient_ids = [upwatchly_alert_recipient.ops.id]
}
resource "upwatchly_monitor" "site" {
  name                = "Site %[1]s"
  url                 = "https://example.com/health"
  regions             = ["EU"]
  interval_seconds    = 300
  linked_domain_id    = upwatchly_domain.main.id
  alert_recipient_ids = [upwatchly_alert_recipient.ops.id]
  http = {
    headers    = { "X-Token" = "SECRET_HEADER" }
    method     = "POST"
    body       = "SECRET_BODY"
    assertions = [{ source = "response_time", operator = "lt", value = "2000" }]
  }
  notification = {
    triggers             = ["down", "recovers"]
    alert_delay_seconds  = 120
    min_confirmations    = 2
  }
}
resource "upwatchly_monitor" "database" {
  name    = "Database %[1]s"
  url     = "example.com"
  regions = ["EU"]
  tcp     = { port = 80 }
}
resource "upwatchly_healthcheck" "backup" {
  name                 = "Backup %[1]s"
  cron_expression      = "0 3 * * *"
  grace_period_seconds = 1800
}
resource "upwatchly_server" "web" {
  name        = "web %[1]s"
  description = "Front"
}
data "upwatchly_alert_recipient" "ops" {
  name = upwatchly_alert_recipient.ops.name
}
data "upwatchly_domain" "main" {
  domain_name = upwatchly_domain.main.domain_name
}
`

const changed = `
resource "upwatchly_alert_recipient" "ops" {
  name        = "On-call %[1]s"
  channel     = "email"
  destination = "success+oncall-%[1]s@simulator.amazonses.com"
}
resource "upwatchly_domain" "main" {
  domain_name = "example.com"
  name        = "Main %[1]s"
  check_whois = false
  paused      = true
}
resource "upwatchly_monitor" "site" {
  name                = "Site %[1]s"
  url                 = "https://example.com/?key=SECRET_QUERY"
  regions             = ["EU"]
  interval_seconds    = 300
  paused              = true
  alert_recipient_ids = []
  http                = { expected_status_to = 399 }
}
resource "upwatchly_monitor" "database" {
  name    = "Database %[1]s"
  url     = "example.com"
  regions = ["EU"]
  tcp     = { port = 443, tls = true }
}
resource "upwatchly_healthcheck" "backup" {
  name                 = "Backup %[1]s"
  interval_seconds     = 3600
  grace_period_seconds = 60
}
resource "upwatchly_server" "web" {
  name                    = "web %[1]s"
  disk_threshold_percent  = 70
  disk_alert_muted_mounts = ["/boot"]
}
`

func lifecycle(prefix, name string) []resource.TestStep {
	importStep := func(address string, ignore ...string) resource.TestStep {
		return resource.TestStep{ResourceName: address, ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: ignore}
	}
	return []resource.TestStep{
		{
			Config: prefix + fmt.Sprintf(everything, name),
			Check: resource.ComposeAggregateTestCheckFunc(
				attrs("upwatchly_monitor.site", "timeout_seconds", "30", "paused", "false", "http.max_redirects", "5",
					"http.headers.X-Token", "SECRET_HEADER", "http.body", "SECRET_BODY", "http.assertions.0.value", "2000", "alert_recipient_ids.#", "1"),
				attrs("upwatchly_monitor.database", "tcp.tls", "false"),
				resource.TestCheckResourceAttrPair("data.upwatchly_alert_recipient.ops", "id", "upwatchly_alert_recipient.ops", "id"),
				resource.TestCheckResourceAttrPair("data.upwatchly_domain.main", "id", "upwatchly_domain.main", "id"),
				attrs("upwatchly_domain.main", "name", "example.com", "check_ssl", "true", "check_whois", "true"),
				attrs("upwatchly_healthcheck.backup", "timezone", "UTC"),
				attrs("upwatchly_server.web", "report_interval_seconds", "60", "cpu_threshold_percent", "90"),
				resource.TestMatchResourceAttr("upwatchly_healthcheck.backup", "ping_url", regexp.MustCompile(`^https://.+/.+/ping$`)),
				resource.TestMatchResourceAttr("upwatchly_server.web", "agent_token", regexp.MustCompile(`.{8}`)),
			),
		},
		importStep("upwatchly_alert_recipient.ops", "destination"),
		importStep("upwatchly_domain.main"),
		importStep("upwatchly_monitor.site", "http.headers", "http.body", "notification"),
		importStep("upwatchly_monitor.database"),
		importStep("upwatchly_healthcheck.backup"),
		importStep("upwatchly_server.web"),
		{
			Config: prefix + fmt.Sprintf(changed, name),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("upwatchly_monitor.site", plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction("upwatchly_healthcheck.backup", plancheck.ResourceActionUpdate),
			}},
			Check: resource.ComposeAggregateTestCheckFunc(
				attrs("upwatchly_monitor.site", "paused", "true", "alert_recipient_ids.#", "0", "regions.#", "1",
					"url", "https://example.com/?key=SECRET_QUERY", "http.method", "GET"),
				resource.TestCheckNoResourceAttr("upwatchly_monitor.site", "http.headers.%"),
				resource.TestCheckNoResourceAttr("upwatchly_monitor.site", "http.body"),
				resource.TestCheckNoResourceAttr("upwatchly_monitor.site", "linked_domain_id"),
				attrs("upwatchly_domain.main", "paused", "true", "check_whois", "false", "alert_recipient_ids.#", "1"),
				attrs("upwatchly_healthcheck.backup", "interval_seconds", "3600"),
				resource.TestCheckNoResourceAttr("upwatchly_healthcheck.backup", "timezone"),
				resource.TestCheckNoResourceAttr("upwatchly_server.web", "description"),
				attrs("upwatchly_server.web", "disk_alert_muted_mounts.#", "1"),
			),
		},
		{Config: prefix + strings.ReplaceAll(fmt.Sprintf(changed, name), "= true\n", "= false\n"), Check: attrs("upwatchly_monitor.site", "paused", "false")},
	}
}

func TestLifecycle(t *testing.T) {
	server := start(t)
	run(t, lifecycle(config(server, ""), "tf")...)
	for _, family := range []string{"monitors", "domains", "healthchecks", "servers", "alert-recipients"} {
		if left := server.Count(family); left != 0 {
			t.Errorf("%d %s left after destroy", left, family)
		}
	}
}

// TestAccLifecycle runs against a real API: TF_ACC=1 UPWATCHLY_API_KEY=... go test -run TestAcc ./internal/provider
func TestAccLifecycle(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			if os.Getenv("UPWATCHLY_API_KEY") == "" {
				t.Fatal("UPWATCHLY_API_KEY must be set")
			}
		},
		ProtoV6ProviderFactories: factories,
		Steps:                    lifecycle("", acctest.RandomWithPrefix("tfacc")),
	})
}

const monitor = `
resource "upwatchly_monitor" "m" {
  name    = "Site"
  url     = "https://example.com"
  regions = ["EU"]
  %s
}`

func TestMonitorTypeChangeReplaces(t *testing.T) {
	server := start(t)
	run(t,
		resource.TestStep{Config: config(server, fmt.Sprintf(monitor, "http = {}"))},
		resource.TestStep{
			Config:           config(server, strings.Replace(fmt.Sprintf(monitor, "ping = {}"), "https://", "", 1)),
			ConfigPlanChecks: action("upwatchly_monitor.m", plancheck.ResourceActionDestroyBeforeCreate),
		})
}

func TestChangesMadeInTheApp(t *testing.T) {
	server := start(t)
	const site = `http = { headers = { A = "1" } }`
	edit := func(change func(map[string]any)) func() {
		return func() {
			if server.Edit("monitors", change) != 1 {
				t.Fatal("expected one monitor")
			}
		}
	}
	settings := func(data map[string]any) map[string]any { return data["configuration"].(map[string]any) }
	step := func(kind plancheck.ResourceActionType, change func(map[string]any)) resource.TestStep {
		return resource.TestStep{
			PreConfig: edit(change), Config: config(server, fmt.Sprintf(monitor, site)), ConfigPlanChecks: action("upwatchly_monitor.m", kind),
		}
	}
	run(t,
		resource.TestStep{Config: config(server, fmt.Sprintf(monitor, site))},
		// Not in the configuration, so Terraform leaves these alone.
		step(plancheck.ResourceActionNoop, func(data map[string]any) {
			data["isPaused"] = true
			data["alertRecipientIds"] = []any{"33333333-3333-4333-8333-333333333333"}
			data["interval"] = 600
			data["notificationPolicy"] = map[string]any{"alertDelaySeconds": 5}
		}),
		step(plancheck.ResourceActionUpdate, func(data map[string]any) { data["regions"] = []any{"NA"} }),
		step(plancheck.ResourceActionUpdate, func(data map[string]any) { data["url"] = "https://example.com/?a=b" }),
		step(plancheck.ResourceActionUpdate, func(data map[string]any) { settings(data)["headers"] = map[string]any{"B": "2"} }),
		step(plancheck.ResourceActionUpdate, func(data map[string]any) { settings(data)["body"] = "text" }),
		resource.TestStep{
			PreConfig: func() { server.Remove("monitors") }, Config: config(server, fmt.Sprintf(monitor, site)),
			ConfigPlanChecks: action("upwatchly_monitor.m", plancheck.ResourceActionCreate),
		})
	if headers := server.Find(http.MethodPatch, ""); len(headers) == 0 {
		t.Fatal("no updates were sent")
	}
}

func TestSecretsAreSentOnlyWhenTheyChange(t *testing.T) {
	server := start(t)
	private := strings.Replace(monitor, "https://example.com", "https://example.com/?key=1", 1)
	run(t,
		resource.TestStep{Config: config(server, fmt.Sprintf(private, `http = { headers = { A = "1" } }`))},
		resource.TestStep{Config: config(server, strings.Replace(fmt.Sprintf(private, `http = { headers = { A = "1" } }`), "Site", "New", 1))})
	updates := server.Find(http.MethodPatch, "")
	if len(updates) != 1 {
		t.Fatal(len(updates), "updates")
	}
	if _, sent := updates[0].Body["url"]; sent {
		t.Error("the unchanged URL was sent")
	}
	if _, sent := updates[0].Body["configuration"].(map[string]any)["headers"]; sent {
		t.Error("the unchanged headers were sent")
	}
}

func TestKeyOfAnotherWorkspaceKeepsTheState(t *testing.T) {
	server := start(t)
	site := config(server, fmt.Sprintf(monitor, "http = {}"))
	run(t,
		resource.TestStep{Config: site},
		resource.TestStep{
			PreConfig: func() { server.Workspace = "99999999-9999-4999-8999-999999999999" },
			Config:    site, ExpectError: regexp.MustCompile("belongs to another workspace"),
		},
		resource.TestStep{
			PreConfig: func() { server.Workspace = mockapi.Workspace },
			Config:    site, ConfigPlanChecks: action("upwatchly_monitor.m", plancheck.ResourceActionNoop),
		})
}

func TestServerIntervalBelowThePlanMinimum(t *testing.T) {
	server := start(t)
	run(t, resource.TestStep{
		Config:             config(server, `resource "upwatchly_server" "s" {`+"\n name = \"s\"\n report_interval_seconds = 10\n}"),
		ExpectNonEmptyPlan: true,
		Check:              attrs("upwatchly_server.s", "report_interval_seconds", "10"),
	})
}

func TestMissingPermissions(t *testing.T) {
	server := start(t)
	drop := func(name string) {
		for i, operation := range server.Operations {
			if operation == name {
				server.Operations[i] = "other"
			}
		}
	}
	drop("get_server_agent_token")
	drop("create_monitor")
	run(t,
		resource.TestStep{
			Config: config(server, `resource "upwatchly_server" "s" { name = "s" }`),
			Check:  resource.TestCheckNoResourceAttr("upwatchly_server.s", "agent_token"),
		},
		resource.TestStep{Config: config(server, fmt.Sprintf(monitor, "http = {}")), ExpectError: regexp.MustCompile("Missing operations: create_monitor")})
}

func TestDataSources(t *testing.T) {
	server := start(t)
	resources := `
resource "upwatchly_domain" "a" { domain_name = "a.example.com" }
resource "upwatchly_domain" "b" { domain_name = "b.example.com" }
resource "upwatchly_alert_recipient" "r" {
  name        = "Chat"
  channel     = "telegram"
  destination = "-1001234567890"
}`
	run(t, resource.TestStep{Config: config(server, resources)}, resource.TestStep{
		Config: config(server, resources+`
data "upwatchly_domain" "b" { domain_name = "b.example.com" }
data "upwatchly_domain" "a" { id = upwatchly_domain.a.id }
data "upwatchly_alert_recipient" "r" { name = "Chat" }`),
		Check: resource.ComposeAggregateTestCheckFunc(
			resource.TestCheckResourceAttrPair("data.upwatchly_domain.b", "id", "upwatchly_domain.b", "id"),
			attrs("data.upwatchly_domain.a", "domain_name", "a.example.com"),
			resource.TestCheckResourceAttrPair("data.upwatchly_alert_recipient.r", "id", "upwatchly_alert_recipient.r", "id"),
			func(*terraform.State) error { return nil },
		),
	}, resource.TestStep{
		Config: config(server, resources+"\ndata \"upwatchly_domain\" \"x\" { domain_name = \"x.example.com\" }"), ExpectError: regexp.MustCompile("Found 0"),
	})
}

func TestValidation(t *testing.T) {
	server := start(t)
	invalid := func(text, message string) resource.TestStep {
		return resource.TestStep{Config: config(server, text), PlanOnly: true, ExpectError: regexp.MustCompile(message)}
	}
	recipient := func(name, channel, destination string) string {
		return fmt.Sprintf("resource \"upwatchly_alert_recipient\" \"r\" {\n name = %q\n channel = %q\n destination = %q\n}", name, channel, destination)
	}
	run(t,
		invalid(fmt.Sprintf(monitor, ""), "(?s)one .*must be.*configured|Missing Attribute"),
		invalid(fmt.Sprintf(monitor, "http = {}\n ping = {}"), "Invalid Attribute Combination"),
		invalid(fmt.Sprintf(monitor, "ping = {}"), "Invalid host"),
		invalid(fmt.Sprintf(monitor, "http = { expected_status_from = 400 }"), "Invalid status range"),
		invalid(strings.Replace(fmt.Sprintf(monitor, "http = {}"), "https://", "", 1), "Invalid URL"),
		invalid(`resource "upwatchly_domain" "d" { domain_name = "https://example.com" }`, "lowercase hostname"),
		invalid("resource \"upwatchly_domain\" \"d\" {\n domain_name = \"example.com\"\n check_ssl = false\n check_whois = false\n}", "No checks are turned on"),
		invalid("resource \"upwatchly_healthcheck\" \"h\" {\n name = \"h\"\n interval_seconds = 60\n timezone = \"UTC\"\n grace_period_seconds = 1\n}", "cron_expression"),
		invalid(recipient("a@example.com", "email", "A@example.com"), "repeats the destination"),
		invalid(recipient("Chat", "telegram", "@channel"), "Invalid Telegram chat"),
		invalid(recipient("Chat", "slack", "x"), "channel"),
	)
}

func TestWrongKey(t *testing.T) {
	server := start(t)
	run(t, resource.TestStep{
		Config:      strings.Replace(config(server, fmt.Sprintf(monitor, "http = {}")), "test-key", "wrong", 1),
		ExpectError: regexp.MustCompile("Could not check the API key"),
	})
}
