package maylisten

import "context"

// Handler is the code behind the may-listen function, with a method for each of its channels.
// The methods are in the other files here. rdk created this file once; from now on it is
// yours, and rdk will not touch it again.
//
// Log with the context that a method gets, as in slog.InfoContext(ctx, ...), so lines carry
// the request and trace ids. Methods may be called concurrently if the function is
// configured for concurrency.
type Handler struct{}

// New runs once per cold start: read config here. An AWS client made here has no
// credentials, as the function has none of its own: the methods get the caller's.
func New(ctx context.Context) (*Handler, error) { return &Handler{}, nil }
