package namelist

import "testing"

// A name whose row has no letter count is found right against a letter of another script, which a script written
// without spaces puts there as a matter of course, and a name that itself mixes scripts is still found.
//
// What it costs when this fails: hatch names passes a text that holds a listed name.
func TestANameAgainstAnotherScriptIsFound(t *testing.T) {
	t.Parallel()
	const mixed = "vex北京"
	for _, c := range []struct{ name, list, text string }{
		{"Han before", wordGlue, "中" + wordGlue},
		{"Han after", wordGlue, wordGlue + "中"},
		{"Han on both sides", wordGlue, "中" + wordGlue + "中"},
		{"two words", wordTwo, "中brindle ostrava中"},
		{"two words run together", wordTwo, "中brindleostrava中"},
		{"words joined by a hyphen", "brindle-ostrava", "中brindle-ostrava中"},
		{"a digit stays with the letters before it", "vexhollow7", "vexhollow7中"},
		{"a mark stays with the letters before it", "vexhollow\u0301", "vexhollow\u0301中"},
		{"a Han name against Latin letters", "北京", "see" + "北京" + "now"},
		{"a name that mixes scripts", mixed, "see " + mixed + " now"},
	} {
		l := listOf(t, false, c.list)
		if len(l.Find(c.text)) == 0 {
			t.Errorf("%s: not found", c.name)
		}
	}
	// A letter of the same script right against the name makes a longer word, which the letter count is for.
	if ms := listOf(t, false, wordGlue).Find("é" + wordGlue); len(ms) != 0 {
		t.Error("a row with no count found a word glued inside another of its own script")
	}
}
