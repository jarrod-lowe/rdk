package schema

// TokenUse is a login token that a definition asks its callers for: one of a user pool of the
// project's, with one scope. Each place says where that is written.
type TokenUse struct {
	Pool, Scope string
	File        string // empty if the definition itself names it
	PoolLine    int
	PoolField   string
	ScopeLine   int
	ScopeField  string
}

// TokenScope is a scope that a login token can have.
type TokenScope struct {
	Name string // in the definition of who issues the token
	// InToken is the scope as a token has it. It is the same in every environment.
	InToken string
	// Clients are the apps that may ask for it, sorted. If there are none, no token has it.
	Clients []string
}
