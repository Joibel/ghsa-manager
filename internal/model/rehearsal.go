package model

import (
	"fmt"
	"time"
)

// Rehearsal is the last merge rehearsal's inputs and result words.
type Rehearsal struct {
	Heads   map[string]string `json:"heads"`   // HeadKey → the SHA merged
	Bases   map[string]string `json:"bases"`   // branch → the upstream SHA merged onto
	Results map[string]string `json:"results"` // GHSA → result word
	At      time.Time         `json:"at"`
	Order   []string          `json:"order"`
}

// HeadKey names one fix PR of one advisory, e.g. "GHSA-aaaa-bbbb-cccc#12".
func HeadKey(ghsa string, pr int) string {
	return fmt.Sprintf("%s#%d", ghsa, pr)
}
