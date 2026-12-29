package store

// Snapshot is every task as one read of the store found it. It answers without
// reading again, and a later write does not change it. Its values are shared:
// the caller must not change them.
type Snapshot struct {
	tasks []Task
	find  func(ref string) (Task, []Event, error)
}

// NewSnapshot is for backends. tasks are as Tasks lists them; find returns the
// task ref names and its log, both from the same read, or the error Task gives.
func NewSnapshot(tasks []Task, find func(ref string) (Task, []Event, error)) *Snapshot {
	return &Snapshot{tasks: tasks, find: find}
}

// Tasks lists every task, newest first.
func (s *Snapshot) Tasks() []Task { return s.tasks }

// Task resolves ref as Store.Task does.
func (s *Snapshot) Task(ref string) (Task, error) {
	t, _, err := s.find(ref)
	return t, err
}

// Findings returns a task's findings as Store.Findings does.
func (s *Snapshot) Findings(ref string) ([]Finding, error) {
	_, log, err := s.find(ref)
	if err != nil {
		return nil, err
	}
	_, findings, _, _ := Fold(log)
	return findings, nil
}
