// Package event extracts metadata-only usage records from OTLP traces.
package event

import "time"

// Event contains the usage and attribution data consumed by the cost engine.
type Event struct {
	EventID              string
	TS                   time.Time
	AppID                string
	Provider             string
	UsedProviderFallback bool `json:"-"`
	Model                string
	TokensIn             int64
	TokensOut            int64
	TokensCached         *int64
	TokensCacheWrite     *int64
	TokensReasoning      *int64
	ReasoningEffort      *string
	UsesTools            *bool
	UsesStructuredOutput *bool
	Agent                *string
	Env                  *string
	LatencyMS            *int64
	StatusCode           *int
	RetryCount           *int64
	IsStream             *bool
	OutcomeStatus        *string
}
