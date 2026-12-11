package publicapi

type responseCode struct {
	code    int
	message string
}

var statuses = map[string]responseCode{
	"pending":             {100, "No completed detection"},
	"consistent":          {200, "Model fingerprint matches the expected model"},
	"suspected_drift":     {210, "Model fingerprint differs from the expected model"},
	"persistent_drift":    {220, "Repeated model fingerprint deviation"},
	"uncertain":           {230, "Detection result is inconclusive"},
	"reference_uncovered": {240, "Expected model is missing from the reference dataset"},
	"unavailable":         {250, "Detection unavailable"},
	"interrupted":         {260, "Detection interrupted"},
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

func status(value string) responseCode {
	if code, ok := statuses[value]; ok {
		return code
	}
	return responseCode{0, "Unknown detection status"}
}

// Store records retain internal state identifiers. The HTTP projection always
// translates both new and historical records into the same public contract.
type runResponse struct {
	Run
	StatusCode int    `json:"statusCode"`
	ReasonCode int    `json:"reasonCode,omitempty"`
	Message    string `json:"message"`
}

func publishRun(run Run) runResponse {
	state := status(run.StatusCode)
	reason := reasons[run.ReasonCode]
	if reason.code != 0 {
		state.message = reason.message
	}
	return runResponse{Run: run, StatusCode: state.code, ReasonCode: reason.code, Message: state.message}
}

type targetResponse struct {
	Target
	StatusCode      int          `json:"statusCode"`
	Message         string       `json:"message"`
	LastAttempt     *runResponse `json:"lastAttempt"`
	LastValidResult *runResponse `json:"lastValidResult"`
}

func publishTarget(target Target) targetResponse {
	state := status(target.StatusCode)
	resp := targetResponse{Target: target, StatusCode: state.code, Message: state.message}
	if target.LastAttempt != nil {
		run := publishRun(*target.LastAttempt)
		resp.LastAttempt = &run
	}
	if target.LastValidResult != nil {
		run := publishRun(*target.LastValidResult)
		resp.LastValidResult = &run
	}
	return resp
}
