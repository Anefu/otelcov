// Command otelcov-plugin-otelcol-contrib-0.131 is the stage plugin for
// otelcol-contrib collectors 0.130 to 0.133, built from collector-contrib
// 0.131 (internal/plugins/otelcolcontrib; decisions 76 and 80). otelcov
// starts it; it isn't meant to be run by hand.
package main

import (
	"github.com/Anefu/otelcov/internal/plugins/otelcolcontrib"
	"github.com/Anefu/otelcov/pkg/plugin"
)

func main() { plugin.Serve(otelcolcontrib.New(otelcolcontrib.Range{Min: "0.130", Max: "0.133"})) }
