// Package lexorank implements fractional ordering keys: a rank string that
// sorts between two existing ranks without touching siblings. Pure — shared
// by server and wasm client.
//
// Ranks use ASCII order for digits and letters, including older ranks with
// numeric suffixes. '0' and 'z' are the per-position bounds.
package lexorank

import (
	"fmt"
	"strings"
)

const (
	alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	minChar  = '0'
	maxChar  = 'z'
)

func idx(c byte) int { return strings.IndexByte(alphabet, c) }

func charAt(i int) byte { return alphabet[i] }

// Mid returns a rank strictly between a and b (a < b, both in the rank
// alphabet). Empty a means "before all"; empty b means "after all".
func Mid(a, b string) (string, error) {
	switch {
	case !valid(a) || !valid(b):
		return "", fmt.Errorf("lexorank: ranks must contain only ASCII letters and digits")
	case a != "" && b != "" && a >= b:
		return "", fmt.Errorf("lexorank: a (%q) must sort before b (%q)", a, b)
	case a == "" && b == "":
		return "u", nil
	case a == "":
		return before(b)
	case b == "":
		return after(a), nil
	}
	return between(a, b)
}

func valid(rank string) bool {
	for i := 0; i < len(rank); i++ {
		if idx(rank[i]) < 0 {
			return false
		}
	}
	return true
}

// Fill assigns increasing ranks between lo and hi. Splitting from the center
// leaves room for later moves on either side of every assigned rank.
func Fill(ranks []string, lo, hi string) error {
	if len(ranks) == 0 {
		return nil
	}
	middle := len(ranks) / 2
	rank, err := Mid(lo, hi)
	if err != nil {
		return err
	}
	ranks[middle] = rank
	if err := Fill(ranks[:middle], lo, rank); err != nil {
		return err
	}
	return Fill(ranks[middle+1:], rank, hi)
}

// before returns a rank below s, leaving room where the alphabet allows it.
func before(s string) (string, error) {
	tail := strings.TrimLeft(s, string(minChar))
	if tail == "" {
		if len(s) > 1 {
			return s[:len(s)-1], nil
		}
		return "", fmt.Errorf("lexorank: cannot go below %q", s)
	}
	prefix := s[:len(s)-len(tail)]
	return prefix + string(charAt(idx(tail[0])-1)) + string(maxChar), nil
}

// after returns the smallest rank strictly above s.
func after(s string) string {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] != maxChar {
			next := s[:i] + string(charAt(idx(s[i])+1))
			if i == len(s)-1 {
				return next
			}
			return next + strings.Repeat(string(minChar), len(s)-i-2) + "a"
		}
	}
	if s == "" {
		return "a"
	}
	// An exhausted suffix gets six more digits. Keeping that width on a
	// carry avoids growing the rank again after only one run of letters.
	return s + "00000a"
}

func between(a, b string) (string, error) {
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if i == len(a) {
		tail, err := before(b[i:])
		if err != nil {
			return "", err
		}
		return a + tail, nil
	}
	low, high := idx(a[i]), idx(b[i])
	if high-low > 1 {
		return a[:i] + string(charAt((low+high)/2)), nil
	}
	// Once the first differing character is taken from a, any extension
	// above a is below b, regardless of the following characters in b.
	return a[:i+1] + after(a[i+1:]), nil
}
