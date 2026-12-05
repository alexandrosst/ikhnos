// Package clip cuts text to a size without breaking it. It imports nothing of this repository, so that every package that
// bounds a string (the kernel, the agent, the link probes, the facts limits) can share the one cut instead of each keeping a
// copy, some of which used to slice bytes and leave half a character behind.
package clip

import "unicode/utf8"

// Bytes returns s cut to at most n bytes, never in the middle of a character. Half a character is not valid UTF-8: proto.Marshal
// refuses a string field holding one, and a log line or a page shows it as garbage.
func Bytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 0 {
		n = 0
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
