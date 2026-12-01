package classify

import (
	"runtime"
	"testing"
)

func TestClassify(t *testing.T) {
	t.Parallel()

	c := New()

	tests := []struct {
		name string
		path string
		want Category
	}{
		{"windows itself", `C:\Windows\System32`, System},
		{"installed software", `C:\Program Files\Something`, System},
		{"paging file", `C:\pagefile.sys`, System},
		{"recycle bin", `C:\$Recycle.Bin`, System},

		{"update leftovers", `C:\Windows\SoftwareDistribution\Download`, System},
		{"temp", `C:\Users\me\AppData\Local\Temp`, Cache},
		{"browser cache", `C:\Users\me\AppData\Local\Google\Chrome\User Data\Default\Cache`, Cache},
		{"a log file", `C:\Users\me\app\server.log`, Cache},
		{"a crash dump", `C:\Users\me\app\crash.dmp`, Cache},

		{"node modules", `C:\Users\me\proj\node_modules`, Rebuildable},
		{"go module cache", `C:\Users\me\go\pkg\mod\github.com\x`, Rebuildable},
		{"build output", `C:\Users\me\proj\target`, Rebuildable},
		{"python bytecode", `C:\Users\me\proj\__pycache__`, Rebuildable},
		{"a virtualenv", `C:\Users\me\proj\.venv`, Rebuildable},

		{"documents", `C:\Users\me\Documents\tax`, Data},
		{"a git repository", `C:\Users\me\proj\.git`, Data},
		{"downloads", `C:\Users\me\Downloads`, Data},

		{"something unrecognised", `C:\Users\me\proj\src`, Unknown},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := c.Classify(tc.path); got.Category != tc.want {
				t.Errorf("Classify(%q) = %q (rule %q), want %q",
					tc.path, got.Category, got.Rule, tc.want)
			}
		})
	}
}

func TestSystemBeatsEverythingElse(t *testing.T) {
	t.Parallel()

	// A cache inside Windows is still not something to suggest deleting:
	// the ordering of the rules is the safety property here, not a detail.
	c := New()

	for _, p := range []string{
		`C:\Windows\Temp`,
		`C:\Program Files\App\Cache`,
		`C:\Windows\Logs`,
	} {
		if got := c.Classify(p); got.Category != System {
			t.Errorf("Classify(%q) = %q, want system", p, got.Category)
		}
	}
}

func TestCacheInsideAProjectIsStillCache(t *testing.T) {
	t.Parallel()

	c := New()

	// The opposite failure: inheriting the project's category would hide
	// the thing actually taking the space.
	got := c.Classify(`C:\Users\me\Documents\proj\node_modules`)
	if got.Category != Rebuildable {
		t.Errorf("Classify = %q, want rebuildable", got.Category)
	}
}

func TestUnderScopesARule(t *testing.T) {
	t.Parallel()

	c := New()

	// A disk image in Downloads is worth pointing at.
	if got := c.Classify(`C:\Users\me\Downloads\ubuntu.iso`); got.Category != Data {
		t.Errorf("iso in Downloads = %q, want data", got.Category)
	}
	// The same extension deep inside a build tree should not borrow that
	// rule's note about forgotten installers.
	got := c.Classify(`C:\Users\me\proj\artifacts\firmware.img`)
	if got.Rule == "disk images and archives" {
		t.Error("the Downloads-scoped rule fired outside Downloads")
	}
}

func TestCaseSensitivityFollowsThePlatform(t *testing.T) {
	t.Parallel()

	c := New()
	got := c.Classify(`C:\Users\me\NODE_MODULES`)

	if runtime.GOOS == "windows" {
		if got.Category != Rebuildable {
			t.Errorf("on Windows paths are case insensitive, got %q", got.Category)
		}
		return
	}
	if got.Category == Rebuildable {
		t.Error("on a case sensitive filesystem NODE_MODULES is a different directory")
	}
}

func TestReclaimable(t *testing.T) {
	t.Parallel()

	// This is what the report adds up when it says how much could come
	// back, so getting it wrong overstates the win.
	for cat, want := range map[Category]bool{
		Cache:       true,
		Rebuildable: true,
		Data:        false,
		System:      false,
		Unknown:     false,
	} {
		if got := cat.Reclaimable(); got != want {
			t.Errorf("%q.Reclaimable() = %v, want %v", cat, got, want)
		}
	}
}

func TestEmptyCategoryLabelsAsUnknown(t *testing.T) {
	t.Parallel()

	var c Category
	if c.Label() != "unknown" {
		t.Errorf("empty category label = %q", c.Label())
	}
}

func TestClassifyHandlesOddPaths(t *testing.T) {
	t.Parallel()

	c := New()
	for _, p := range []string{"", ".", "/", `C:\`, `\\server\share`, "relative/path"} {
		// The only requirement is not to panic on whatever a filesystem
		// hands over.
		_ = c.Classify(p)
	}
}

func TestForwardSlashPathsWork(t *testing.T) {
	t.Parallel()

	c := New()
	if got := c.Classify("/home/me/proj/node_modules"); got.Category != Rebuildable {
		t.Errorf("Classify = %q, want rebuildable", got.Category)
	}
}

func TestWithRules(t *testing.T) {
	t.Parallel()

	c := WithRules([]Rule{{Name: "mine", Category: Cache, Segments: []string{"scratch"}}})

	if got := c.Classify("/tmp/scratch"); got.Rule != "mine" {
		t.Errorf("custom rule did not fire, got %+v", got)
	}
	// And the built-in rules are gone, which is the point of replacing them.
	if got := c.Classify("/proj/node_modules"); got.Category != Unknown {
		t.Errorf("a built-in rule survived WithRules: %+v", got)
	}
}

func TestDeepestMatchWins(t *testing.T) {
	t.Parallel()

	c := New()

	tests := []struct {
		name string
		path string
		want Category
	}{
		{
			// Found by a test running inside AppData\Local\Temp, where
			// every project underneath read as cache because an ancestor
			// said so and the rule for it happened to sit earlier.
			name: "a project under Temp is judged on what it is",
			path: `C:\Users\me\AppData\Local\Temp\work\Documents`,
			want: Data,
		},
		{
			name: "dependencies inside documents",
			path: `C:\Users\me\Documents\proj\node_modules`,
			want: Rebuildable,
		},
		{
			name: "a cache inside dependencies",
			path: `C:\Users\me\proj\node_modules\Cache`,
			want: Cache,
		},
		{
			name: "an ancestor still decides when nothing deeper matches",
			path: `C:\Users\me\Downloads\whatever\inner`,
			want: Data,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := c.Classify(tc.path); got.Category != tc.want {
				t.Errorf("Classify(%q) = %q (rule %q), want %q",
					tc.path, got.Category, got.Rule, tc.want)
			}
		})
	}
}

func TestSystemIsAVetoAtAnyDepth(t *testing.T) {
	t.Parallel()

	c := New()

	// The one exception to deepest-wins, and it is deliberate: suggesting
	// that anything under Windows is safe to delete is the failure mode
	// that costs somebody an afternoon.
	for _, p := range []string{
		`C:\Windows\Temp\somejob\node_modules`,
		`C:\Program Files\App\logs`,
		`C:\Windows\SoftwareDistribution\Download\Cache`,
	} {
		if got := c.Classify(p); got.Category != System {
			t.Errorf("Classify(%q) = %q, want system", p, got.Category)
		}
	}
}

func TestPathSpanningRuleStillMatches(t *testing.T) {
	t.Parallel()

	// A pattern crossing a separator cannot be decided one component at a
	// time, so it is checked last against the whole path.
	c := New()
	if got := c.Classify(`C:\Users\me\go\pkg\mod\github.com\x\y`); got.Category != Rebuildable {
		t.Errorf("Classify = %q (rule %q), want rebuildable", got.Category, got.Rule)
	}
}
