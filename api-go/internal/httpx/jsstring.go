package httpx

// UTF16Len returns s measured in UTF-16 code units — JavaScript's string
// .length. Every bound copied from the TypeScript side (email 254, password
// 200, displayName 80) was checked with `.length`, so Go must count the same
// way or a surrogate-pair-heavy value passes one server and fails the other.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}
