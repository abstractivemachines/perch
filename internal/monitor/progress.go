package monitor

type Progress struct {
	Phase     string
	Completed int
	Total     int
	Found     int
	Path      string
}

type Reporter func(Progress)

func (r Reporter) report(progress Progress) {
	if r != nil {
		r(progress)
	}
}
