package edits

import "testing"

func TestUnified(t *testing.T) {
	old := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nl\nm\n"
	next := "a\nb\nc\nD\ne\nf\ng\nh\ni\nj\nl\nm\nk\n"
	want := `--- a/x
+++ b/x
@@ -1,7 +1,7 @@
 a
 b
 c
-d
+D
 e
 f
 g
@@ -10,3 +10,4 @@
 j
 l
 m
+k
`
	if got := Unified("a/x", "b/x", old, next); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if Unified("a", "b", "same\n", "same\n") != "" {
		t.Error("equal files have no diff")
	}
}
