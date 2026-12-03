package presentation

import "testing"

func TestFixturesKeepArticleAndRichDiscussionDistinct(t *testing.T) {
	pages := Fixtures()
	for _, name := range []string{"article", "login-required"} {
		items := pages[name].Comments.Items
		if len(items) != 1 || len(items[0].Children) != 0 {
			t.Errorf("unexpected discussion for %s: %#v", name, items)
		}
	}
	items := pages["components"].Comments.Items
	if len(items) != 1 || len(items[0].Children) != 1 {
		t.Errorf("example reply missing from components: %#v", items)
	}
}
