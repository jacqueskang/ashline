package recommend

import (
	"regexp"
	"testing"
)

func TestRuleRegistry(t *testing.T) {
	codePattern := regexp.MustCompile(`^ASH[1-9][0-9]{2}$`)
	codes := make(map[string]struct{})
	ids := make(map[string]struct{})
	rules := AllRules()
	if len(rules) != 10 {
		t.Fatalf("expected 10 registered rules, got %d", len(rules))
	}

	for i, rule := range rules {
		if !codePattern.MatchString(rule.Code) {
			t.Errorf("rule code %q does not match %s", rule.Code, codePattern)
		}
		if _, exists := codes[rule.Code]; exists {
			t.Errorf("duplicate rule code %q", rule.Code)
		}
		codes[rule.Code] = struct{}{}
		if _, exists := ids[rule.ID]; exists {
			t.Errorf("duplicate rule ID %q", rule.ID)
		}
		ids[rule.ID] = struct{}{}

		wantTier := int(rule.Code[3] - '0')
		if rule.Tier != wantTier {
			t.Errorf("%s has tier %d, want tier from code: %d", rule.Code, rule.Tier, wantTier)
		}
		if i > 0 && rules[i-1].Code >= rule.Code {
			t.Errorf("AllRules is not sorted by code: %q before %q", rules[i-1].Code, rule.Code)
		}
	}
}

func TestRuleLookup(t *testing.T) {
	tests := []struct {
		value string
		code  string
		id    string
	}{
		{CodeLosslessUpgrade, CodeLosslessUpgrade, RuleLosslessUpgrade},
		{"ash101", CodeLosslessUpgrade, RuleLosslessUpgrade},
		{"LOSSLESS_UPGRADE", CodeLosslessUpgrade, RuleLosslessUpgrade},
		{"  cross_provider_switch  ", CodeCrossProviderSwitch, RuleCrossProviderSwitch},
		{CodeCrossProviderSwitch, CodeCrossProviderSwitch, RuleCrossProviderSwitch},
	}
	for _, tc := range tests {
		rule, ok := LookupRule(tc.value)
		if !ok || rule.Code != tc.code || rule.ID != tc.id {
			t.Errorf("LookupRule(%q) = %+v, %v; want code %s ID %s", tc.value, rule, ok, tc.code, tc.id)
		}
		if got := RuleCode(tc.value); got != tc.code {
			t.Errorf("RuleCode(%q) = %q, want %q", tc.value, got, tc.code)
		}
	}
	if _, ok := LookupRule("ASH999"); ok {
		t.Fatal("LookupRule(ASH999) unexpectedly succeeded")
	}
	if got := RuleCode("unknown_rule"); got != "" {
		t.Fatalf("RuleCode(unknown_rule) = %q, want empty", got)
	}
}

func TestRuleRegistryMapping(t *testing.T) {
	want := map[string]string{
		CodeLosslessUpgrade:      RuleLosslessUpgrade,
		CodeDeprecatedModel:      RuleDeprecatedModel,
		CodePromptCaching:        RulePromptCaching,
		CodeCacheWriteOverhead:   RuleCacheWriteOverhead,
		CodeBatchAPI:             RuleBatchAPI,
		CodeLongContextTierCliff: RuleLongContextTierCliff,
		CodeExcessiveRetries:     RuleExcessiveRetries,
		CodeDowngradeCandidate:   RuleDowngradeCandidate,
		CodeOverthinkingEffort:   RuleOverthinkingEffort,
		CodeCrossProviderSwitch:  RuleCrossProviderSwitch,
	}
	for _, rule := range AllRules() {
		if wantID, ok := want[rule.Code]; !ok || wantID != rule.ID {
			t.Errorf("unexpected registry mapping %s -> %s", rule.Code, rule.ID)
		}
	}
}
