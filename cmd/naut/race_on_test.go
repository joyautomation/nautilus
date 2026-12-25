//go:build race

package main

const raceEnabled = true

// raceTimeScale stretches the time a child naut gets to start or to end. It
// is slower under the race detector, and on a loaded runner a check that
// takes 21 s alone passed the 2 minutes it had (#2162).
const raceTimeScale = 2
