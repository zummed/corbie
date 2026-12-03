//go:build noui

package main

import "github.com/zummed/corbie/client/cli"

// A build with the tag noui has no UI.
var ui []cli.Command
