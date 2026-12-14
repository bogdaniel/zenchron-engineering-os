package agentkernel

// TokenUsage is a set of provider-reported token counts. A nil count is unknown, never zero. Input is every input
// token; CachedInput (served from a provider cache) and CacheWriteInput (written to one) are parts of Input.
type TokenUsage struct {
	Input           *int64 `json:"input"`
	Output          *int64 `json:"output"`
	CachedInput     *int64 `json:"cached_input"`
	CacheWriteInput *int64 `json:"cache_write_input"`
	// Partial says some call's usage was not reported, so every known count is a lower bound (#1000).
	Partial bool `json:"partial,omitempty"`
}

// Count returns a pointer to n, for building TokenUsage literals.
func Count(n int64) *int64 { return &n }

// add sums two accounts dimension by dimension. A dimension unknown in either stays unknown, and a partial account makes
// the sum partial, so a lower bound is never reported as a total.
func (usage TokenUsage) add(other TokenUsage) TokenUsage {
	sum := func(left, right *int64) *int64 {
		if left == nil || right == nil {
			return nil
		}
		return Count(*left + *right)
	}
	return TokenUsage{Input: sum(usage.Input, other.Input), Output: sum(usage.Output, other.Output),
		CachedInput:     sum(usage.CachedInput, other.CachedInput),
		CacheWriteInput: sum(usage.CacheWriteInput, other.CacheWriteInput), Partial: usage.Partial || other.Partial}
}

// plausible turns impossible reported counts into unknown, never into a wrong known number: a negative count, or cached
// and cache-write input exceeding the input they are part of. Recovered from engine/loop.go plausibleUsage.
func (usage TokenUsage) plausible() TokenUsage {
	if usage.Output != nil && *usage.Output < 0 {
		usage.Output = nil
	}
	for _, count := range []*int64{usage.Input, usage.CachedInput, usage.CacheWriteInput} {
		if count != nil && *count < 0 {
			usage.Input, usage.CachedInput, usage.CacheWriteInput = nil, nil, nil
			return usage
		}
	}
	if usage.Input == nil {
		return usage
	}
	cached, written := knownOrZero(usage.CachedInput), knownOrZero(usage.CacheWriteInput)
	// Compared by subtraction so huge counts cannot overflow past the check.
	if cached > *usage.Input || written > *usage.Input-cached {
		usage.Input, usage.CachedInput, usage.CacheWriteInput = nil, nil, nil
	}
	return usage
}

func knownOrZero(count *int64) int64 {
	if count == nil {
		return 0
	}
	return *count
}
