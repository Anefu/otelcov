// Command otelcov-plugin-otelcol-contrib-0.134 is the stage plugin for
// otelcol-contrib collectors 0.134 to 0.136, built from collector-contrib
// 0.134 (internal/plugins/otelcolcontrib; decision 76). otelcov starts it;
// it isn't meant to be run by hand.
package main

import (
	"github.com/Anefu/otelcov/internal/plugins/otelcolcontrib"
	"github.com/Anefu/otelcov/pkg/plugin"
)

func main() { plugin.Serve(otelcolcontrib.New(otelcolcontrib.Range{Min: "0.134", Max: "0.136"})) }
