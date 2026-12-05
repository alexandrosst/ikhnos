package chart

import (
	"strings"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

// The default redaction patterns mask what looks like a secret and leave counts alone: ".*token.*" also masked
// gen_ai.usage.input_tokens and output_tokens (the token usage of every LLM call) and OpenInference's llm.token_count.*.
// Proven with the rendered processor in the real collector, for both charts.
func TestRedactionMasksTokensButNotTokenCounts(t *testing.T) {
	agent := render(t, withTel("--set", "telemetry.applicationLogs.logs.enabled=true")...).configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	operator := operatorRender(t).configmaps["op-regional-operator-config"].Data["otel-collector-config.yaml"]
	kept := map[string]string{"gen_ai.usage.input_tokens": "12", "gen_ai.usage.output_tokens": "7", "llm.token_count.prompt": "5",
		"gen_ai.request.max_tokens": "256"}
	masked := []string{"access_token", "http.request.header.x-auth-token", "csrftoken", "db.password", "client_secret",
		"http.request.header.authorization", "x-api-key", "session.cookie"}
	var attrs []string
	for k, v := range kept {
		attrs = append(attrs, `{"key":"`+k+`","value":{"intValue":"`+v+`"}}`)
	}
	for _, k := range masked {
		attrs = append(attrs, `{"key":"`+k+`","value":{"stringValue":"s3cret-value"}}`)
	}
	body := `{"resourceLogs":[{"resource":{"attributes":[` + strings.Join(attrs, ",") + `]},"scopeLogs":[{"logRecords":[{"body":{"stringValue":"x"}}]}]}]}`
	for name, raw := range map[string]string{"agent": agent, "operator": operator} {
		var cfg map[string]any
		if err := sigsyaml.Unmarshal([]byte(raw), &cfg); err != nil {
			t.Fatal(err)
		}
		cfg["processors"] = map[string]any{"redaction": cfg["processors"].(map[string]any)["redaction"]}
		cfg["service"].(map[string]any)["pipelines"] = map[string]any{"logs": map[string]any{"receivers": []any{"otlp"}, "processors": []any{"redaction"}}}
		b, _ := sigsyaml.Marshal(cfg)
		res := otlpThroughCollector(t, string(b), []string{"logs"}, map[string]string{"logs": body})[0]
		for k, v := range kept {
			if got := res[k]; got != v {
				t.Errorf("%s: %s = %v, want %s kept", name, k, got, v)
			}
		}
		for _, k := range masked {
			if got := res[k]; got == "s3cret-value" {
				t.Errorf("%s: %s was not masked", name, k)
			}
		}
	}
}
