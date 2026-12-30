package notify

import "time"

type Event struct {
	Kind        string    `json:"kind,omitempty"`
	Source      string    `json:"source"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	Details     string    `json:"details"`
	Action      string    `json:"action,omitempty"`
	Result      string    `json:"result,omitempty"`
	Time        time.Time `json:"time"`
	Channels    []Channel `json:"channels,omitempty"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	// Title, when set, is the event in one readable line, such as "CPU at
	// 91% (threshold 90%)", and stands in for "name status" in every
	// channel's heading.
	Title string `json:"title,omitempty"`
	// Target is what a rule tripped on, for a rule that watches several
	// targets under its one name.
	Target string `json:"target,omitempty"`
	// Host is the machine the event happened on. Deliver fills it in, so no
	// caller has to, and one that forgot would not be noticed.
	Host string `json:"host,omitempty"`
	// Plain is Details for a person, where Details is written for a program:
	// "SIGKILL, not reported as OOM-killed" for "category=unknown reason=...".
	// Everything but the webhook shows it.
	Plain string `json:"plain,omitempty"`
	// Late is set while an alert that could not be sent is sent again.
	Late bool `json:"-"`
	// held is the file Hold keeps the event in, for Deliver to go on with.
	held string
}
