package main

// pinned lists the runtime's direct dependencies at the versions rdk compiled
// and tested lambdaruntime against, which are those of rdk's own go.mod. The
// build checks that this module's go.mod requires each at no lower than this,
// and the tidy-failure message tells the user to `go get` exactly these rather
// than let `go mod tidy` pick the latest.
var pinned = []pin{}
