package reply

import "testing"

func TestInlineCode(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: "gpt-5", want: "`gpt-5`"},
		{in: "a`b", want: "``a`b``"},
		{in: "`x`", want: "`` `x` ``"},
		{in: "a\nb", want: "`a b`"},
	}
	for _, tc := range tests {
		if got := InlineCode(tc.in); got != tc.want {
			t.Fatalf("InlineCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEscape(t *testing.T) {
	if got, want := Escape("*a_b* [c]\nd"), `\*a\_b\* \[c\] d`; got != want {
		t.Fatalf("Escape = %q, want %q", got, want)
	}
}
