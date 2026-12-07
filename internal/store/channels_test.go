package store

import "testing"

// What an agent was not given after all is not kept as given; what is kept by name is found by
// the start of its name.
func TestInjectionRemovedAndKeptUnder(t *testing.T) {
	s, _ := open(t)
	for _, in := range []Injection{{Session: "s1", Channel: "c", Input: "i1", Seq: 1, Record: "{}"}, {Session: "s1", Channel: "c", Input: "i2", Seq: 2, Record: "{}"}} {
		if err := s.AddInjection(in); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveInjection("s1", "i2"); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Injections("s1", 0); err != nil || len(rows) != 1 || rows[0].Input != "i1" {
		t.Errorf("injections: %+v %v", rows, err)
	}
	for k, v := range map[string]string{"calls:a": "1", "calls:b": "2", "callsx": "3", "other": "4"} {
		if err := s.Keep(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.KeptUnder("calls:"); err != nil || len(got) != 2 || got["calls:a"] != "1" || got["calls:b"] != "2" {
		t.Errorf("kept under calls: %+v %v", got, err)
	}
}

// Mine: the last a person said in a channel is the reader's (its member or its login), whatever
// agents said since; another person speaking after it, it is not.
func TestUnreadMine(t *testing.T) {
	s, _ := open(t)
	add := func(author, kind string) {
		t.Helper()
		if _, _, err := s.AddChannelMessage(ChannelMessage{Channel: "c", Author: author, Kind: kind, Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	mine := func() Unread {
		t.Helper()
		us, err := s.UnreadOf("me", "login:me")
		if err != nil || len(us) != 1 {
			t.Fatal(us, err)
		}
		return us[0]
	}
	add("bob", "user")
	if _, err := s.SetChannelRead("c", "me", "me", 1); err != nil {
		t.Fatal(err)
	}
	if u := mine(); u.Mine || u.N != 0 {
		t.Errorf("nothing said by me: %+v", u)
	}
	add("login:me", "user")
	add("agent:a", "said")
	add("agent:a", "event")
	if u := mine(); !u.Mine || u.N != 1 {
		t.Errorf("answered: %+v", u)
	}
	add("bob", "user")
	if u := mine(); u.Mine || u.N != 2 {
		t.Errorf("another spoke since: %+v", u)
	}
}
