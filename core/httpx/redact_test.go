package httpx

import "testing"

func TestRedactURL(t *testing.T) {
	cases := map[string]string{
		"https://api.example.com/v1/items?$skiptoken=SECRET&x=1": "https://api.example.com/v1/items",
		"https://user:pass@api.example.com/a/b#frag":             "https://api.example.com/a/b",
		"https://api.example.com/a%2Fb?":                         "https://api.example.com/a%2Fb",
		"/relative/path?token=abc":                               "/relative/path",
		"https://api.example.com":                                "https://api.example.com",
		"":                                                       "",
		"http://[::1":                                            RedactedURL,
		"https://api.example.com/%zz?token=abc":                  RedactedURL,
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}
