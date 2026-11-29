package core

import "testing"

func TestCleanLinkMessage(t *testing.T) {
	cases := []struct{ in, want string }{
		{"<p>Hello <b>there</b></p>", "<p>Hello <strong>there</strong></p>"},
		{"<div>One</div><div>Two<br></div>", "<p>One</p><p>Two<br></p>"},
		{"<ul><li><i>a</i></li><li>b</li></ul>", "<ul><li><em>a</em></li><li>b</li></ul>"},
		{`<p onclick="x()" style="color:red" class="c">Hi</p>`, "<p>Hi</p>"},
		{`<a href="https://pock.example/x?a=1&b=2" onclick="x()">site</a>`, `<p><a href="https://pock.example/x?a=1&amp;b=2" target="_blank" rel="noopener noreferrer nofollow">site</a></p>`},
		{`<a href="javascript:alert(1)">bad</a>`, "<p>bad</p>"},
		{`<a href=" JaVaScRiPt:alert(1)">bad</a>`, "<p>bad</p>"},
		{`<a href="mailto:hi@pock.example">mail</a>`, `<p><a href="mailto:hi@pock.example" target="_blank" rel="noopener noreferrer nofollow">mail</a></p>`},
		{"<script>alert(1)</script><p>ok</p>", "<p>ok</p>"},
		{"<img src=x onerror=alert(1)><p>ok</p>", "<p>ok</p>"},
		{"<svg><script>alert(1)</script></svg>text", "<p>text</p>"},
		{"<span>plain &lt;b&gt;</span>", "<p>plain &lt;b&gt;</p>"},
		{"<p>unclosed <strong>bold", "<p>unclosed <strong>bold</strong></p>"},
		{"<h1>Title</h1>", "<h2>Title</h2>"},
		{"<style>p{}</style>  <p>a</p>", "<p>a</p>"},
		// what Chrome's editor really leaves: a bare first line, empty paragraphs, an empty last line
		{"Hi Sam, <strong>please</strong>&nbsp;send.<p></p><ul><li>Plans</li><li><br></li></ul><p>Questions</p><p><br></p>", "<p>Hi Sam, <strong>please</strong>\u00a0send.</p><ul><li>Plans</li></ul><p>Questions</p>"},
		{"one<br>two<div>three</div>", "<p>one<br>two</p><p>three</p>"},
		{"<span>Hi <b>there</b></span> you", "<p>Hi <strong>there</strong> you</p>"},
		{`<a href="https://a.com"><a href="https://b.com">x</a></a>`, `<p><a href="https://b.com" target="_blank" rel="noopener noreferrer nofollow">x</a></p>`},
	}
	for _, c := range cases {
		got, err := CleanLinkMessage(c.in)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if got == nil || *got != c.want {
			t.Errorf("%q:\n got %v\nwant %q", c.in, shown(got), c.want)
		}
	}
	for _, empty := range []string{"", "   ", "<p><br></p>", "<p> </p><div></div>", "<script>x</script>"} {
		if got, err := CleanLinkMessage(empty); err != nil || got != nil {
			t.Errorf("%q should be no message, got %v %v", empty, shown(got), err)
		}
	}
	long := make([]byte, MaxLinkMessage+1)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := CleanLinkMessage(string(long)); err == nil {
		t.Error("an over-long message was kept")
	}
}

func shown(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
