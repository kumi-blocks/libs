package runmode

import "testing"

func TestParse(t *testing.T) {
	cases := map[string]struct {
		api, worker bool
		ok          bool
	}{
		"api":    {true, false, true},
		"worker": {false, true, true},
		"all":    {true, true, true},
		"":       {ok: false},
		"API":    {ok: false},
		"query":  {ok: false},
	}
	for in, want := range cases {
		m, err := Parse(in)
		if (err == nil) != want.ok {
			t.Errorf("Parse(%q) err = %v", in, err)
			continue
		}
		if want.ok && (m.RunsAPI() != want.api || m.RunsWorker() != want.worker) {
			t.Errorf("Parse(%q) = api:%v worker:%v", in, m.RunsAPI(), m.RunsWorker())
		}
	}
}
