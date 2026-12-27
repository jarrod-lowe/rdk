package main

// pin is a module the generated Lambda code imports, directly or not, and the
// lowest version of it the build accepts.
type pin struct{ Path, Version string }

// pinned lists the runtime's direct dependencies at the versions rdk compiled
// and tested lambdaruntime against. A test in rdk asserts they match rdk's own
// go.mod exactly, so they cannot drift. The build checks the user's go.mod
// requires each at no lower than this, and the tidy-failure message tells the
// user to `go get` exactly these rather than let `go mod tidy` pick the latest.
//
// golang.org/x/net is here although only the others import it: they ask for a
// version with a known vulnerability (GO-2026-7051). `go mod tidy` keeps the
// higher one, as an indirect requirement. Take it out when they ask for no less.
var pinned = []pin{
	{"github.com/aws/aws-lambda-go", "v1.55.1"},
	{"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda", "v0.73.0"},
	{"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda/xrayconfig", "v0.73.0"},
	{"go.opentelemetry.io/contrib/propagators/aws", "v1.48.0"},
	{"go.opentelemetry.io/otel", "v1.48.0"},
	{"go.opentelemetry.io/otel/trace", "v1.48.0"},
	{"golang.org/x/net", "v0.64.0"},
}
