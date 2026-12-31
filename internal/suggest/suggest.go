// Package suggest finds what the author of a definition probably meant. It is a leaf package, so that
// the kinds can use it as well as parse, which imports them.
package suggest

// Nearest returns the candidate closest to s, when one is close enough that a
// typo is the likely explanation. Short names get a tighter budget: at two
// edits, a four-letter word is no longer a misspelling of another.
func Nearest(s string, candidates []string) (string, bool) {
	budget := 2
	if len(s) < 4 {
		budget = 1
	}
	best, bestDist := "", budget+1
	for _, c := range candidates {
		if d := editDistance(s, c); d < bestDist {
			best, bestDist = c, d
		}
	}
	return best, bestDist <= budget
}

// editDistance is Levenshtein distance, computed over two rolling rows rather
// than a full matrix. Inputs are single definition keys, so this is small by
// construction.
func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	curr := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		curr[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(br)]
}
