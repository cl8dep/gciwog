package auth

import (
	"testing"

	"gciwog/internal/forge"
)

func TestIsAdmin(t *testing.T) {
	two := map[string]forge.Login{"github": nil, "forgejo": nil}
	one := map[string]forge.Login{"github": nil}
	for _, c := range []struct {
		name   string
		logins map[string]forge.Login
		admins []string
		forge  string
		login  string
		want   bool
	}{
		{"qualified, own forge", two, []string{"github:root"}, "github", "root", true},
		{"qualified, same login on another forge", two, []string{"github:root"}, "forgejo", "root", false},
		{"bare with two forges", two, []string{"root"}, "github", "root", false},
		{"bare with one forge", one, []string{"root"}, "github", "root", true},
		{"bare, other login", one, []string{"root"}, "github", "ana", false},
		{"qualified with one forge", one, []string{"github:root"}, "github", "root", true},
		{"both forges listed", two, []string{"github:root", "forgejo:root"}, "forgejo", "root", true},
	} {
		if got := New(c.logins, nil, c.admins, "").isAdmin(c.forge, c.login); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestAdminWarnings(t *testing.T) {
	two := map[string]forge.Login{"github": nil, "forgejo": nil}
	one := map[string]forge.Login{"github": nil}
	for _, c := range []struct {
		logins map[string]forge.Login
		admins []string
		want   int
	}{
		{two, []string{"root"}, 1},
		{two, []string{"github:root", "forgejo:ana"}, 0},
		{two, []string{"gitlab:root"}, 1},
		{one, []string{"root", "github:ana"}, 0},
		{one, []string{"forgejo:ana"}, 1},
	} {
		if got := New(c.logins, nil, c.admins, "").AdminWarnings(); len(got) != c.want {
			t.Errorf("%v with %d forges: %v, want %d warnings", c.admins, len(c.logins), got, c.want)
		}
	}
}
