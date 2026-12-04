package chaosdial

// CanonicalOps is ops as the plain maps admitcapture reads, each typed literal
// respelled canonically: an offset with no colon or a fraction of any length is
// accepted, and an op with a naive policy is left to that policy.
func CanonicalOps(ops []Op) []map[string]any { return leniently(ops) }

// ExpectMaps is expect as the decoded maps admitcapture reads.
func ExpectMaps(expect []Expect) []map[string]any { return expectMaps(expect) }
