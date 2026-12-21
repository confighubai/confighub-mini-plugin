// Package words writes counts the way a person would: "1 turn", "3 turns".
package words

import "fmt"

// Count is n and the noun, made plural unless n is 1.
func Count(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// Agree is one form or the other, whichever agrees with n: Agree(1, "was",
// "were") is "was".
func Agree(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
