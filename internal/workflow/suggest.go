package workflow

// gateKinds are the kinds of gate a transition may carry.
var gateKinds = []string{
	GateNoOpenFindings, GateShaIsHead, GateShaIs, GateDependsIn,
	GateFieldSet, GateCounterBelow, GateCommand, GateEvals, GateClaim,
}

// closest returns the candidate nearest to input, or "" when none is close:
// within edit distance 2 and nearer than the input is long. Ties go to the
// alphabetically first.
func closest(input string, candidates []string) string {
	best, bestDist := "", 3
	limit := len([]rune(input))
	for _, c := range candidates {
		d := editDistance(input, c)
		if d == 0 || d > 2 || d >= limit {
			continue
		}
		if d < bestDist || (d == bestDist && c < best) {
			best, bestDist = c, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance between a and b, in characters.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
