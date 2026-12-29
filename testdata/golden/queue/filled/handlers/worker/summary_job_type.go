package worker

// SummaryJob is a message for the worker function.
type SummaryJob struct {
	Account string `json:"account"`
}
