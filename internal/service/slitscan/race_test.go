//go:build race

package slitscan

// The race detector slows image generation about tenfold.
const raceEnabled = true
