package capture

import "testing"

func TestClipboardHTMLText(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"inline", `Hello<b>world</b> &amp; <i>friends</i>`, "Helloworld & friends"},
		{"unicode", `<p>中文 &lt;tag&gt; &#x1F642;&nbsp;ok</p>`, "中文 <tag> 🙂\u00a0ok"},
		{"blocks", `<div>one<br>two</div><p>three</p>`, "one\ntwo\nthree"},
		{"hidden", `<head><style>bad</style></head><script>bad()</script><template><template>hidden</template></template><p>visible</p>`, "visible"},
		{"table", `<table><tr><td>A</td><td>B</td></tr><tr><td>C</td><td>D</td></tr></table>`, "A\tB\nC\tD"},
		{"pre", "<p>before</p><pre>  a\n b &amp; c</pre><p>after</p>", "before\n  a\n b & c\nafter"},
		{"resources", `<link href="https://example.invalid/style.css"><img src="https://example.invalid/image"><p>text</p>`, "text"},
		{"fragment", ` <b>one</b>   <i>two</i><!-- comment --><div>tail`, "one two\ntail"},
		{"empty", `<script>hidden</script>`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clipboardHTMLText([]byte(tc.input)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
