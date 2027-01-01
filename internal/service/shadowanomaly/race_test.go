//go:build race

package shadowanomaly

// The race detector slows image generation about tenfold.
const raceEnabled = true
