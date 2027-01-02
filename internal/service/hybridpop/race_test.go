//go:build race

package hybridpop

// The race detector slows image generation about tenfold.
const raceEnabled = true
