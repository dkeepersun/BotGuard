//go:build race

package motion

// The race detector slows image generation about tenfold.
const raceEnabled = true
