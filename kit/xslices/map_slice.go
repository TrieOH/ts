package xslices

func MapSlice[T, U any](s []T, f func(T) U) []U {
	out := make([]U, len(s))
	for i, v := range s {
		out[i] = f(v)
	}
	return out
}

// Unique is s without repeats, in order, up to limit values.
func Unique[T comparable](s []T, limit int) []T {
	seen := make(map[T]bool, min(len(s), limit))
	out := make([]T, 0, min(len(s), limit))
	for _, v := range s {
		if len(out) == limit {
			break
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
