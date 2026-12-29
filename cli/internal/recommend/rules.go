package recommend

import (
	"sort"
	"strings"

	"github.com/jacqueskang/ashline/cli/internal/intel"
)

// RuleSpec describes a stable rule identifier and the tier it belongs to.
type RuleSpec struct {
	Code       string
	ID         string
	Tier       int
	Name       string
	Deprecated bool
}

type evalContext struct {
	pack             *intel.Pack
	g                *groupStats
	scope            string
	hasCatalog       bool
	canonicalID      string
	spec             intel.ModelSpec
	currentCost      float64
	excludeProviders map[string]struct{}
	stayInCloud      bool
	emitted          map[string]bool
}

type registeredRule struct {
	Spec            RuleSpec
	RequiresCatalog bool
	Eval            func(ctx *evalContext) *Recommendation
}

const (
	CodeLosslessUpgrade      = "ASH101"
	CodeDeprecatedModel      = "ASH102"
	CodePromptCaching        = "ASH103"
	CodeCacheWriteOverhead   = "ASH104"
	CodeBatchAPI             = "ASH105"
	CodeLongContextTierCliff = "ASH106"
	CodeExcessiveRetries     = "ASH107"
	CodeDowngradeCandidate   = "ASH201"
	CodeOverthinkingEffort   = "ASH202"
	CodeCrossProviderSwitch  = "ASH203"
)

// ruleRegistry is the single source of truth for rule metadata and evaluation
// order. ASH101 runs before ASH102 so deprecated models with a compatible
// cheaper or same-price replacement emit only the actionable upgrade rule.
var ruleRegistry = []registeredRule{
	{Spec: RuleSpec{Code: CodeLosslessUpgrade, ID: RuleLosslessUpgrade, Tier: 1, Name: "Lossless upgrade"}, RequiresCatalog: true, Eval: evalASH101},
	{Spec: RuleSpec{Code: CodeDeprecatedModel, ID: RuleDeprecatedModel, Tier: 1, Name: "Deprecated model"}, RequiresCatalog: true, Eval: evalASH102},
	{Spec: RuleSpec{Code: CodePromptCaching, ID: RulePromptCaching, Tier: 1, Name: "Prompt caching"}, RequiresCatalog: true, Eval: evalASH103},
	{Spec: RuleSpec{Code: CodeCacheWriteOverhead, ID: RuleCacheWriteOverhead, Tier: 1, Name: "Cache write overhead"}, RequiresCatalog: true, Eval: evalASH104},
	{Spec: RuleSpec{Code: CodeBatchAPI, ID: RuleBatchAPI, Tier: 1, Name: "Batch API"}, RequiresCatalog: true, Eval: evalASH105},
	{Spec: RuleSpec{Code: CodeLongContextTierCliff, ID: RuleLongContextTierCliff, Tier: 1, Name: "Long context tier cliff"}, RequiresCatalog: true, Eval: evalASH106},
	{Spec: RuleSpec{Code: CodeExcessiveRetries, ID: RuleExcessiveRetries, Tier: 1, Name: "Excessive retries"}, RequiresCatalog: false, Eval: evalASH107},
	{Spec: RuleSpec{Code: CodeDowngradeCandidate, ID: RuleDowngradeCandidate, Tier: 2, Name: "Downgrade candidate"}, RequiresCatalog: true, Eval: evalASH201},
	{Spec: RuleSpec{Code: CodeOverthinkingEffort, ID: RuleOverthinkingEffort, Tier: 2, Name: "Overthinking effort"}, RequiresCatalog: true, Eval: evalASH202},
	{Spec: RuleSpec{Code: CodeCrossProviderSwitch, ID: RuleCrossProviderSwitch, Tier: 2, Name: "Cross-provider switch"}, RequiresCatalog: true, Eval: evalASH203},
}

// RuleCode returns the stable code for a rule ID, or an empty string when the
// ID is not registered.
func RuleCode(ruleID string) string {
	rule, ok := LookupRule(ruleID)
	if !ok {
		return ""
	}
	return rule.Code
}

// LookupRule finds a registered rule by code or ID, without regard to case.
func LookupRule(codeOrID string) (RuleSpec, bool) {
	key := strings.TrimSpace(codeOrID)
	for _, entry := range ruleRegistry {
		if strings.EqualFold(key, entry.Spec.Code) || strings.EqualFold(key, entry.Spec.ID) {
			return entry.Spec, true
		}
	}
	return RuleSpec{}, false
}

// AllRules returns a copy of the rule registry sorted by code.
func AllRules() []RuleSpec {
	rules := make([]RuleSpec, len(ruleRegistry))
	for i, entry := range ruleRegistry {
		rules[i] = entry.Spec
	}
	sort.Slice(rules, func(i, j int) bool {
		return rules[i].Code < rules[j].Code
	})
	return rules
}
