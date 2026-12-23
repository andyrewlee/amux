package tmux

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// parseSessionTagRows
// ---------------------------------------------------------------------------

func TestParseSessionTagRows(t *testing.T) {
	// sep mirrors tagFieldSeparator so the test stays correct if the constant
	// changes. The wire order is id|key1|…|keyN|name — session_id leads and
	// the free-form session_name trails so '|' bytes inside a name cannot
	// shift the positional tag fields.
	sep := tagFieldSeparator

	join := func(parts ...string) string {
		return strings.Join(parts, sep)
	}

	tests := []struct {
		name  string
		lines []string
		keys  []string
		want  []sessionTagRow
	}{
		{
			name:  "nil lines yields nil rows",
			lines: nil,
			keys:  []string{"@a"},
			want:  nil,
		},
		{
			name:  "id and name only, no keys requested",
			lines: []string{join("$1", "sess-a")},
			keys:  nil,
			want:  []sessionTagRow{{ID: "$1", Name: "sess-a", Tags: map[string]string{}}},
		},
		{
			name:  "all tags present and split on the separator",
			lines: []string{join("$1", "v1", "v2", "sess-a")},
			keys:  []string{"@a", "@b"},
			want: []sessionTagRow{
				{ID: "$1", Name: "sess-a", Tags: map[string]string{"@a": "v1", "@b": "v2"}},
			},
		},
		{
			name:  "tag values are whitespace-trimmed",
			lines: []string{join("$1", "  v1  ", " v2 ", "sess-a")},
			keys:  []string{"@a", "@b"},
			want: []sessionTagRow{
				{ID: "$1", Name: "sess-a", Tags: map[string]string{"@a": "v1", "@b": "v2"}},
			},
		},
		{
			name: "name containing the separator stays verbatim in the tail field",
			// A session literally named "probe|pipe" emits its '|' inside the
			// trailing field; SplitN joins it back so tags stay positional.
			lines: []string{join("$7", "v1", "probe|pipe")},
			keys:  []string{"@a"},
			want: []sessionTagRow{
				{ID: "$7", Name: "probe|pipe", Tags: map[string]string{"@a": "v1"}},
			},
		},
		{
			name: "forged name cannot populate tag fields",
			// The old name-first parse read line "victim|1" as
			// Name="victim" @a="1" — letting a foreign session redirect kills.
			// Under id-first it is just a malformed id and drops entirely.
			lines: []string{"victim" + sep + "1"},
			keys:  []string{"@a"},
			want:  nil,
		},
		{
			name:  "non-numeric id token is dropped",
			lines: []string{join("$x", "v1", "sess-a")},
			keys:  []string{"@a"},
			want:  nil,
		},
		{
			name: "row with fewer fields than id+keys+name is dropped",
			// tmux always emits every requested field (empty when unset), so a
			// short line is corruption — never partial output to tolerate.
			lines: []string{join("$1", "v1")},
			keys:  []string{"@a", "@b"},
			want:  nil,
		},
		{
			name:  "unset tags emit as empty fields, not missing fields",
			lines: []string{join("$1", "", "v2", "sess-a")},
			keys:  []string{"@a", "@b"},
			want: []sessionTagRow{
				{ID: "$1", Name: "sess-a", Tags: map[string]string{"@a": "", "@b": "v2"}},
			},
		},
		{
			name: "multiple rows",
			lines: []string{
				join("$1", "1", "sess-a"),
				join("$2", "2", "sess-b"),
			},
			keys: []string{"@a"},
			want: []sessionTagRow{
				{ID: "$1", Name: "sess-a", Tags: map[string]string{"@a": "1"}},
				{ID: "$2", Name: "sess-b", Tags: map[string]string{"@a": "2"}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseSessionTagRows(tt.lines, tt.keys)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseSessionTagRows(%#v, %v) = %#v, want %#v", tt.lines, tt.keys, got, tt.want)
			}
		})
	}
}

// TestParseSessionTagRows_KeyOrderIsPositional confirms keys are mapped to
// fields by their slice position, not sorted or looked up by name. listSessions
// builds the format string in the same key order, so a positional mismatch here
// would silently misattribute tag values.
func TestParseSessionTagRows_KeyOrderIsPositional(t *testing.T) {
	keys := []string{"@z", "@a"} // intentionally not sorted
	line := "$4" + tagFieldSeparator + "zval" + tagFieldSeparator + "aval" + tagFieldSeparator + "sess"
	got := parseSessionTagRows([]string{line}, keys)
	if len(got) != 1 {
		t.Fatalf("expected 1 row, got %d", len(got))
	}
	if got[0].ID != "$4" || got[0].Name != "sess" {
		t.Fatalf("expected id/name $4/sess, got %#v", got[0])
	}
	if got[0].Tags["@z"] != "zval" || got[0].Tags["@a"] != "aval" {
		t.Fatalf("expected positional mapping @z=zval @a=aval, got %#v", got[0].Tags)
	}
	// Guard the key set is exactly the requested keys.
	gotKeys := make([]string, 0, len(got[0].Tags))
	for k := range got[0].Tags {
		gotKeys = append(gotKeys, k)
	}
	sort.Strings(gotKeys)
	if !reflect.DeepEqual(gotKeys, []string{"@a", "@z"}) {
		t.Fatalf("expected keys {@a,@z}, got %v", gotKeys)
	}
}
