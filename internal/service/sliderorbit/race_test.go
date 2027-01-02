//go:build race

package sliderorbit

// The race detector slows image generation about tenfold.
const raceEnabled = true
