package client

// Revision identifies the saved version of the settings.
type Revision struct {
	ConfigRevision string `json:"configRevision"`
}

func (r Revision) Current() string { return r.ConfigRevision }

type Common struct {
	Revision
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	IsPaused          bool     `json:"isPaused"`
	AlertRecipientIDs []string `json:"alertRecipientIds"`
}

type StatusRange struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

type Assertion struct {
	ID              string  `json:"id"`
	Source          string  `json:"source"`
	Operator        string  `json:"operator"`
	Property        *string `json:"property,omitempty"`
	Value           any     `json:"value,omitempty"`
	CaseInsensitive bool    `json:"caseInsensitive"`
}

type CheckSettings struct {
	Type                    string       `json:"type"`
	Method                  *string      `json:"method"`
	FollowRedirects         *bool        `json:"followRedirects"`
	MaxRedirects            *int64       `json:"maxRedirects"`
	DisableKeepAlives       *bool        `json:"disableKeepAlives"`
	ExpectedStatusCodeRange *StatusRange `json:"expectedStatusCodeRange"`
	Assertions              []Assertion  `json:"assertions"`
	AssertionsLogic         *string      `json:"assertionsLogic"`
	HeaderNames             []string     `json:"headerNames"`
	HasBody                 bool         `json:"hasBody"`
	Port                    *int64       `json:"port"`
	TLS                     *bool        `json:"tls"`
}

type NotificationPolicy struct {
	Triggers           []string `json:"triggers,omitempty"`
	AlertDelaySeconds  *int64   `json:"alertDelaySeconds,omitempty"`
	RepeatEveryMinutes *int64   `json:"repeatEveryMinutes,omitempty"`
	MaxRepeats         *int64   `json:"maxRepeats,omitempty"`
	Confirmation       *struct {
		GraceSeconds     *int64 `json:"graceSeconds,omitempty"`
		MinConfirmations *int64 `json:"minConfirmations,omitempty"`
		MinRegions       *int64 `json:"minRegions,omitempty"`
	} `json:"confirmation,omitempty"`
}

type Monitor struct {
	Common
	URL                *string            `json:"url"`
	URLHidden          bool               `json:"urlHidden"`
	Interval           int64              `json:"interval"`
	Timeout            int64              `json:"timeout"`
	Regions            []string           `json:"regions"`
	LinkedDomainID     *string            `json:"linkedDomainId"`
	Configuration      CheckSettings      `json:"configuration"`
	NotificationPolicy NotificationPolicy `json:"notificationPolicy"`
}

type Healthcheck struct {
	Common
	ScheduleKind   string  `json:"scheduleKind"`
	CheckInterval  *int64  `json:"checkInterval"`
	GracePeriod    int64   `json:"gracePeriod"`
	CronExpression *string `json:"cronExpression"`
	Timezone       *string `json:"timezone"`
}

type EnabledChecks struct {
	SSL   bool `json:"ssl"`
	Whois bool `json:"whois"`
}

type Domain struct {
	Common
	DomainName    string        `json:"domainName"`
	EnabledChecks EnabledChecks `json:"enabledChecks"`
}

type Thresholds struct {
	CPUPercent         int64 `json:"cpuPercent"`
	CPUDurationMinutes int64 `json:"cpuDurationMinutes"`
	RAMPercent         int64 `json:"ramPercent"`
	DiskPercent        int64 `json:"diskPercent"`
}

type Server struct {
	Common
	Description          *string    `json:"description"`
	ReportInterval       int64      `json:"reportInterval"`
	GracePeriod          int64      `json:"gracePeriod"`
	Thresholds           Thresholds `json:"thresholds"`
	DiskAlertMutedMounts []string   `json:"diskAlertMutedMounts"`
}

type Recipient struct {
	Revision
	ID                string  `json:"id"`
	Name              *string `json:"name"`
	Channel           string  `json:"channel"`
	MaskedDestination string  `json:"maskedDestination"`
	Active            bool    `json:"active"`
}
