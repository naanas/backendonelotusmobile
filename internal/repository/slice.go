package repository

// ensureSlice returns an empty JSON array instead of null when no rows exist.
func ensureSlice[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}
