package labelpolicy

import "testing"

func TestPrefix(t *testing.T) {
	for in, want := range map[string]string{"": "", "  ": "", "project": "project:", "project:": "project:", " project ": "project:"} {
		if got := Prefix(in); got != want {
			t.Errorf("Prefix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHas(t *testing.T) {
	cases := []struct {
		labels []string
		want   bool
	}{
		{nil, false},
		{[]string{"bug"}, false},
		{[]string{"project:"}, false},
		{[]string{"project: "}, false},
		{[]string{"projects:x"}, false},
		{[]string{"bug", "project:brain"}, true},
	}
	for _, c := range cases {
		if got := Has(c.labels, "project:"); got != c.want {
			t.Errorf("Has(%v) = %v, want %v", c.labels, got, c.want)
		}
	}
}

func TestRemovalRefused(t *testing.T) {
	set := func(s ...string) *[]string { return &s }
	cases := []struct {
		name                 string
		current, add, remove []string
		replace              *[]string
		want                 bool
	}{
		{"remove only project label", []string{"project:a", "bug"}, nil, []string{"project:a"}, nil, true},
		{"remove one of two", []string{"project:a", "project:b"}, nil, []string{"project:a"}, nil, false},
		{"remove other label", []string{"project:a", "bug"}, nil, []string{"bug"}, nil, false},
		{"swap in one edit", []string{"project:a"}, []string{"project:b"}, []string{"project:a"}, nil, false},
		{"set-labels drops project", []string{"project:a"}, nil, nil, set("bug"), true},
		{"set-labels keeps project", []string{"project:a"}, nil, nil, set("project:b"), false},
		{"set-labels empty", []string{"project:a"}, nil, nil, set(), true},
		{"legacy unlabeled stays editable", []string{"bug"}, nil, []string{"bug"}, nil, false},
	}
	for _, c := range cases {
		if got := RemovalRefused("project:", c.current, c.add, c.remove, c.replace); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	if RemovalRefused("", []string{"project:a"}, nil, []string{"project:a"}, nil) {
		t.Error("empty prefix must never refuse")
	}
}
