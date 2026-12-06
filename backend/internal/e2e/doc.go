// Package e2e runs FUSION's real pieces together: the central gateway (otelcol-contrib), Prometheus, Loki and Tempo, each a
// plain process started with the configuration the ikhnos-fusion chart renders, and reads what they stored through the FUSION
// API's client. It catches what the unit tests of either side cannot see: a chart setting a store does not accept, a label
// the API selects on that the pipeline never writes, a join key one store spells differently from another.
//
// The test is behind the e2e build tag and needs the four binaries (see fusion_test.go):
//
//	IKHNOS_OTELCOL=... IKHNOS_PROMETHEUS=... IKHNOS_LOKI=... IKHNOS_TEMPO=... go test -tags e2e ./internal/e2e -count=1
package e2e
