//go:build race

package gaborpop

// The race detector slows image generation about tenfold.
const raceEnabled = true
