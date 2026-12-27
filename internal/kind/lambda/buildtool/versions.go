package main

// pinned is empty here. This file is the only one of the package that is not copied into
// projects: they get one with rdk's list, from templates/versions.go.tmpl. That is so
// that go.mod is the only file with the versions. The tests here have a list of their own.
var pinned []pin
