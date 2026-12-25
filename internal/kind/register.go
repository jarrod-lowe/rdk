package kind

import (
	"github.com/jarrod-lowe/rdk/internal/kind/config"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/rawterraform"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
)

// registry holds every kind keyed by name; regErr captures a duplicate-name
// programming error, surfaced by Validate. This var initializer is the one
// place the set of kinds is declared — adding a kind means adding one line here
// plus its package.
var registry, regErr = buildRegistry(
	config.New(),
	environment.New(),
	lambda.New(),
	s3bucket.New(),
	rawterraform.New(),
)
