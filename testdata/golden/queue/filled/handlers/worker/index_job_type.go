package worker

// IndexJob is a message for the worker function.
type IndexJob struct {
	Account string `json:"account"`
}
