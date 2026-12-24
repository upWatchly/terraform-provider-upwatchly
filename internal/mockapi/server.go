// Package mockapi is an in-memory copy of the parts of the Upwatchly API that the provider uses.
package mockapi

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
)

const Workspace = "11111111-1111-4111-8111-111111111111"

type object = map[string]any

type item struct {
	family   string
	data     object
	revision int
	token    string
}

type Server struct {
	*httptest.Server
	mu    sync.Mutex
	items map[string]*item
	seen  map[string]object
	next  int

	Workspace  string
	Operations []string
	// Intercept answers a request itself when it returns true.
	Intercept func(w http.ResponseWriter, r *http.Request) bool
	Requests  []Request
}

type Request struct {
	Method, Path string
	Header       http.Header
	Body         object
}

var singular = map[string]string{
	"monitors": "monitor", "healthchecks": "healthcheck", "domains": "domain", "servers": "server", "alert-recipients": "alert_recipient",
}

func New() *Server {
	s := &Server{items: map[string]*item{}, seen: map[string]object{}, Workspace: Workspace}
	for _, kind := range singular {
		for _, action := range []string{"get", "create", "update", "delete", "pause", "resume"} {
			s.Operations = append(s.Operations, action+"_"+kind)
		}
		s.Operations = append(s.Operations, "list_"+kind+"s", "get_"+kind+"_configuration")
	}
	s.Operations = append(s.Operations, "get_healthcheck_ping_url", "get_server_agent_token")
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func Fail(w http.ResponseWriter, status int, code string) {
	reply(w, status, object{"error": object{"code": code, "message": code, "requestId": "request"}})
}

// Edit changes a resource as someone in the web app would. It returns the number of matches.
func (s *Server) Edit(family string, change func(data map[string]any)) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, it := range s.items {
		if it.family == family {
			change(it.data)
			it.revision++
			count++
		}
	}
	return count
}

func (s *Server) Remove(family string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.items, func(_ string, it *item) bool { return it.family == family })
}

func (s *Server) Count(family string) int { return s.Edit(family, func(map[string]any) {}) }

// Find returns the recorded requests with this method and path suffix.
func (s *Server) Find(method, suffix string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []Request
	for _, r := range s.Requests {
		if r.Method == method && strings.HasSuffix(r.Path, suffix) {
			found = append(found, r)
		}
	}
	return found
}

func merge(target, source object) {
	for name, value := range source {
		next, isObject := value.(object)
		current, exists := target[name].(object)
		if isObject && exists && name != "headers" {
			merge(current, next)
		} else {
			target[name] = value
		}
	}
}

func defaults(family string, body object) object {
	data := object{"isPaused": false, "alertRecipientIds": []any{}}
	switch family {
	case "monitors":
		merge(data, object{"interval": 60, "notificationPolicy": object{"alertDelaySeconds": 60}})
	case "domains":
		merge(data, object{"name": body["domainName"]})
	}
	merge(data, body)
	return data
}

func pick(data object, names ...string) object {
	result := object{}
	for _, name := range names {
		result[name] = data[name]
	}
	return result
}

func (s *Server) configuration(it *item) object {
	common := []string{"id", "name", "isPaused", "alertRecipientIds"}
	var result object
	switch it.family {
	case "monitors":
		result = pick(it.data, append(common, "url", "interval", "timeout", "regions", "linkedDomainId", "notificationPolicy")...)
		hidden := strings.ContainsAny(fmt.Sprint(it.data["url"]), "?#@")
		result["urlHidden"] = hidden
		if hidden {
			result["url"] = nil
		}
		settings := maps.Clone(it.data["configuration"].(object))
		if settings["type"] == "http" {
			headers, _ := settings["headers"].(object)
			settings["headerNames"] = slices.Sorted(maps.Keys(headers))
			body, _ := settings["body"].(string)
			settings["hasBody"] = body != ""
		}
		delete(settings, "headers")
		delete(settings, "body")
		result["configuration"] = settings
	case "healthchecks":
		result = pick(it.data, append(common, "scheduleKind", "gracePeriod")...)
		names := []string{"cronExpression", "timezone"}
		if it.data["scheduleKind"] == "interval" {
			names = []string{"checkInterval"}
		}
		merge(result, pick(it.data, names...))
	case "domains":
		result = pick(it.data, append(common, "domainName", "enabledChecks")...)
	case "servers":
		result = pick(it.data, append(common, "description", "reportInterval", "gracePeriod", "thresholds", "diskAlertMutedMounts")...)
		// The plan of this workspace allows 30 seconds or more.
		if interval, ok := it.data["reportInterval"].(float64); ok && interval < 30 {
			result["reportInterval"] = 30
		}
	}
	result["configRevision"] = fmt.Sprint(it.revision)
	return result
}

func summary(it *item) object {
	result := object{"id": it.data["id"], "name": it.data["name"], "isPaused": it.data["isPaused"], "configRevision": fmt.Sprint(it.revision)}
	switch it.family {
	case "domains":
		result["domainName"] = it.data["domainName"]
	case "alert-recipients":
		destination := fmt.Sprint(it.data["destination"])
		result["channel"], result["active"] = it.data["channel"], true
		result["maskedDestination"] = destination[:1] + "***" + destination[len(destination)-1:]
	}
	return result
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body object
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &body)
	}
	s.mu.Lock()
	s.Requests = append(s.Requests, Request{r.Method, r.URL.Path, r.Header.Clone(), body})
	intercept := s.Intercept
	s.mu.Unlock()
	if intercept != nil && intercept(w, r) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer test-key" {
		Fail(w, 401, "unauthorized")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	if parts[0] == "access" {
		reply(w, 200, object{"workspace": object{"id": s.Workspace}, "operations": s.Operations})
		return
	}
	if singular[parts[0]] == "" {
		Fail(w, 404, "not_found")
		return
	}
	settings, _ := body["configuration"].(object)
	if headers, sent := settings["headers"]; sent && headers == nil {
		Fail(w, 400, "invalid_request")
		return
	}
	if r.Method != http.MethodGet {
		key := r.Header.Get("Idempotency-Key")
		if key == "" || (r.Method == http.MethodDelete && len(raw) > 0) {
			Fail(w, 400, "invalid_request")
			return
		}
		if saved, ok := s.seen[key]; ok {
			reply(w, 200, saved)
			return
		}
	}
	if len(parts) == 1 {
		s.collection(w, r, parts[0], body)
		return
	}
	it := s.items[parts[1]]
	if it == nil || it.family != parts[0] || s.Workspace != Workspace {
		Fail(w, 404, "not_found")
		return
	}
	if len(parts) == 3 {
		s.nested(w, r, it, parts[2])
		return
	}
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("ETag", fmt.Sprintf("%q", fmt.Sprint(it.revision)))
		reply(w, 200, object{"data": summary(it)})
		return
	case http.MethodPatch, http.MethodDelete:
		match := r.Header.Get("If-Match")
		if match == "" {
			Fail(w, 428, "precondition_required")
			return
		}
		if match != fmt.Sprintf("%q", fmt.Sprint(it.revision)) {
			Fail(w, 412, "precondition_failed")
			return
		}
	}
	if r.Method == http.MethodDelete {
		if it.family == "domains" {
			for _, other := range s.items {
				if other.data["linkedDomainId"] == parts[1] {
					Fail(w, 409, "conflict")
					return
				}
			}
		}
		delete(s.items, parts[1])
	} else {
		if len(body) == 0 {
			Fail(w, 400, "invalid_request")
			return
		}
		merge(it.data, body)
		it.revision++
	}
	s.succeed(w, r, 200, parts[1], it)
}

func (s *Server) succeed(w http.ResponseWriter, r *http.Request, status int, id string, it *item) {
	receipt := object{"status": "succeeded", "operationId": "operation", "result": object{"id": id, "configRevision": fmt.Sprint(it.revision)}}
	s.seen[r.Header.Get("Idempotency-Key")] = receipt
	reply(w, status, receipt)
}

func (s *Server) collection(w http.ResponseWriter, r *http.Request, family string, body object) {
	if r.Method == http.MethodGet {
		if s.Workspace != "" && r.URL.Query().Has("workspaceId") {
			Fail(w, 400, "invalid_request")
			return
		}
		// One item per page, so that clients have to follow the cursor.
		var ids []string
		for id, it := range s.items {
			if it.family == family && id > r.URL.Query().Get("cursor") {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		page := []any{}
		var next any
		if len(ids) > 0 {
			page = append(page, summary(s.items[ids[0]]))
			if len(ids) > 1 {
				next = ids[0]
			}
		}
		reply(w, 200, object{"data": page, "page": object{"nextCursor": next}})
		return
	}
	for _, other := range s.items {
		if family == "domains" && other.family == family && other.data["domainName"] == body["domainName"] {
			Fail(w, 409, "conflict")
			return
		}
	}
	s.next++
	id := fmt.Sprintf("22222222-2222-4222-8222-%012d", s.next)
	it := &item{family: family, data: defaults(family, body), revision: 1, token: "token-" + id}
	it.data["id"] = id
	s.items[id] = it
	s.succeed(w, r, 201, id, it)
}

func (s *Server) nested(w http.ResponseWriter, r *http.Request, it *item, name string) {
	id := it.data["id"]
	switch name {
	case "configuration":
		reply(w, 200, object{"data": s.configuration(it)})
	case "ping-url":
		reply(w, 200, object{"data": object{"id": id, "pingUrl": "https://hc.example.test/" + it.token + "/ping"}})
	case "agent-token":
		reply(w, 200, object{"data": object{"id": id, "agentToken": it.token}})
	case "pause", "resume":
		it.data["isPaused"] = name == "pause"
		it.revision++
		s.succeed(w, r, 200, fmt.Sprint(id), it)
	default:
		Fail(w, 404, "not_found")
	}
}
