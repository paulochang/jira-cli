package client

// Worklog is a Tempo worklog as the CLI reads it. Started keeps Tempo's
// timestamp text; callers take the date from its first 10 bytes.
//
// There are no JSON tags yet: the JSON mapping comes from the Phase 0
// fixtures and arrives with the Tempo reads.
type Worklog struct {
	ID              int
	Started         string
	Seconds         int
	BillableSeconds int
	Comment         string
	Issue           struct{ Key, Summary string }
	Worker, Account string
}

// ScheduleDay is one day of the user's Tempo work schedule. RequiredSeconds
// is 0 on a non-working day or holiday.
//
// There are no JSON tags yet: the JSON mapping comes from the Phase 0
// fixtures and arrives with the Tempo reads.
type ScheduleDay struct {
	Date, Type, Holiday string
	RequiredSeconds     int
}
