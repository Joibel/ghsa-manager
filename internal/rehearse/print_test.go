package rehearse

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrint(t *testing.T) {
	rep := Report{Outcomes: []Outcome{
		{GHSA: "GHSA-dddd-eeee-ffff", Kind: Clean},
		{GHSA: "GHSA-aaaa-bbbb-cccc", Kind: Collides, With: 1, Conflicts: map[string][]string{
			"release-4.1": {"c.go"},
			"main":        {"a.go", "b.go"},
		}},
	}}
	var b strings.Builder
	require.NoError(t, Print(&b, rep))
	assert.Equal(t, ""+
		" 1  GHSA-dddd-eeee-ffff  clean\n"+
		" 2  GHSA-aaaa-bbbb-cccc  collides with 1\n"+
		"      main: a.go, b.go\n"+
		"      release-4.1: c.go\n", b.String())
}
