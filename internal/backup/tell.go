package backup

import "github.com/Higangssh/homebutler/internal/deliberate"

// tellAll is deliberate.Tell. A variable, so that no test starts a container in a
// real daemon.
var tellAll = deliberate.Tell

// tell lets the watchers of every user know that this job is about to pause or
// stop the containers, until untell. It is best effort: without the image, and
// without a way to pull it, those of other users report them as down. It is then
// not tried again, since each try can take a while.
func (j *job) tell(users []dataUser) {
	if j.cannotTell || len(users) == 0 {
		return
	}
	names := make([]string, len(users))
	for i, u := range users {
		names[i] = u.Name
	}
	over, err := tellAll(j.ctx, j.what, names)
	if err != nil {
		j.cannotTell = true
		return
	}
	j.told = append(j.told, over)
}

// untell is called when the containers run again.
func (j *job) untell() {
	for _, over := range j.told {
		over()
	}
	j.told = nil
}
