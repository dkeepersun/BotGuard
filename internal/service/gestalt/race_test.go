//go:build race

package gestalt

// The race detector slows image generation about tenfold.
const raceEnabled = true
