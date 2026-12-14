package network

// RuleScope exposes the scope census to the specs, which fail while a rule id
// has no entry.
func RuleScope(id string) (int, bool) {
	effect, ok := ruleScope[id]
	return int(effect), ok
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

// SetWorkers makes a view spread its work over count goroutines, whatever
// GOMAXPROCS says, and returns what puts it back.
func SetWorkers(count int) (restore func()) {
	was := workers
	workers = func(int) int { return count }
	return func() { workers = was }
}
