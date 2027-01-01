//go:build race

package clickicon

// The race detector slows image generation about tenfold.
const raceEnabled = true
