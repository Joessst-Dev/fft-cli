package network

// RuleScope exposes the scope census to the specs, which fail while a rule id
// has no entry.
func RuleScope(id string) (int, bool) {
	e, ok := ruleScope[id]
	return int(e), ok
}

// RuleScopeLen is how many rules the census classifies.
func RuleScopeLen() int { return len(ruleScope) }

// ScopeUnaffected is the census value of a rule that reads no connections.
const ScopeUnaffected = int(scopeUnaffected)

// BaselineKeyed exposes the baseline-key census to the specs, which fail while
// a rule id has no entry.
func BaselineKeyed(id string) bool {
	_, ok := baselineKeys[id]
	return ok
}

// BaselineKeyedLen is how many rules the census classifies.
func BaselineKeyedLen() int { return len(baselineKeys) }
