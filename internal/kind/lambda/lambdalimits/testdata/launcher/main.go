// The launcher of the tests: the same as the main that rdk will generate.
package main

import "github.com/jarrod-lowe/rdk/internal/kind/lambda/lambdalimits/launch"

func main() { launch.Start("function") }
