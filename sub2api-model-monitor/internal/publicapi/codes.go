package publicapi

type responseCode struct {
	code    int
	message string
}

var outcomes = map[string]int{
	"consistent":          200,
	"suspected_drift":     200,
	"persistent_drift":    200,
	"reference_uncovered": 200,
	"uncertain":           230,
	"unavailable":         250,
	"interrupted":         260,
	"skipped":             270,
}

var reasons = map[string]responseCode{
	"not_configured":                {1001, "Detection configuration changed"},
	"account_unavailable":           {1002, "Account information unavailable"},
	"account_unschedulable":         {1003, "Account is not schedulable"},
	"account_changed":               {1004, "Account platform or type changed"},
	"challenge_error":               {1005, "Could not generate detection challenges"},
	"routing_error":                 {1006, "Could not verify the probe route"},
	"interrupted":                   {1007, "Detection interrupted"},
	"storage_error":                 {1008, "Could not read or update detection state"},
	"daily_budget":                  {1009, "Daily request limit reached"},
	"attribution_unverified":        {1010, "Could not verify the upstream account"},
	"score_error":                   {1011, "Could not score detection samples"},
	"rate_limited":                  {1012, "Upstream request rate limited"},
	"upstream_unavailable":          {1013, "Upstream temporarily unavailable"},
	"model_or_protocol_unavailable": {1014, "Model or protocol unavailable"},
	"timeout":                       {1015, "Detection request timed out"},
	"sample_failed":                 {1016, "No complete detection response"},
	"no_recent_user_usage":          {1017, "No user usage recorded since the last completed detection"},
}

var httpErrors = map[string]responseCode{
	"invalid_filter":     {40001, "Invalid query parameters"},
	"invalid_account":    {40002, "Invalid account ID"},
	"invalid_time":       {40003, "Invalid timestamp"},
	"invalid_time_range": {40004, "Invalid time range"},
	"invalid_limit":      {40005, "Invalid page size"},
	"invalid_cursor":     {40006, "Invalid pagination cursor"},
	"origin_denied":      {40301, "Origin is not allowed"},
	"not_found":          {40401, "Resource not found"},
	"method_not_allowed": {40501, "Method not allowed"},
	"not_ready":          {50301, "Service is not ready"},
	"read_unavailable":   {50302, "Detection data is temporarily unavailable"},
}

// Historical string states and internal recheck policy are projected into
// collection outcomes plus the underlying model observation.
type runResponse struct {
	Run
	OutcomeCode           int     `json:"outcomeCode"`
	StatusCode            *string `json:"statusCode,omitempty"`
	ConsecutiveRounds     *int    `json:"consecutiveRounds,omitempty"`
	ReasonCode            int     `json:"reasonCode,omitempty"`
	Message               string  `json:"message,omitempty"`
	ExpectedModelsCovered *bool   `json:"expectedModelsCovered,omitempty"`
}

func publishRun(run Run) runResponse {
	reason := reasons[run.ReasonCode]
	response := runResponse{Run: run, OutcomeCode: outcomes[run.StatusCode], ReasonCode: reason.code, Message: reason.message}
	switch run.StatusCode {
	case "consistent", "suspected_drift", "persistent_drift", "reference_uncovered":
		covered := run.StatusCode != "reference_uncovered"
		response.ExpectedModelsCovered = &covered
	}
	return response
}

type targetResponse struct {
	Target
	LastAttempt   *runResponse `json:"lastAttempt"`
	LastScoredRun *runResponse `json:"lastScoredRun"`
}

func publishTarget(target Target) targetResponse {
	resp := targetResponse{Target: target}
	if target.LastAttempt != nil {
		run := publishRun(*target.LastAttempt)
		resp.LastAttempt = &run
	}
	if target.LastScoredRun != nil {
		run := publishRun(*target.LastScoredRun)
		resp.LastScoredRun = &run
	}
	return resp
}
