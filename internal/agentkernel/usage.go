package agentkernel

// TokenUsage is a set of provider-reported token counts. A nil count is unknown, never zero. Input is every input
// token; CachedInput (served from a provider cache) and CacheWriteInput (written to one) are parts of Input.
type TokenUsage struct {
	Input           *int64 `json:"input"`
	Output          *int64 `json:"output"`
	CachedInput     *int64 `json:"cached_input"`
	CacheWriteInput *int64 `json:"cache_write_input"`
}

// Count returns a pointer to n, for building TokenUsage literals.
func Count(n int64) *int64 { return &n }

// add sums two accounts dimension by dimension; a dimension unknown in either stays unknown, so a partial sum is never
// reported as a total.
func (usage TokenUsage) add(other TokenUsage) TokenUsage {
	sum := func(left, right *int64) *int64 {
		if left == nil || right == nil {
			return nil
		}
		return Count(*left + *right)
	}
	return TokenUsage{Input: sum(usage.Input, other.Input), Output: sum(usage.Output, other.Output),
		CachedInput: sum(usage.CachedInput, other.CachedInput), CacheWriteInput: sum(usage.CacheWriteInput, other.CacheWriteInput)}
}
