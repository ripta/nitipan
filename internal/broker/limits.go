package broker

import "time"

// Limits bound what a host nobody approved can make the broker keep and do. Each is a constant that
// serves as the default of a field here, as DefaultTerm does for the term. No limit is in the broker's
// config file, and tests inject other values. A zero field takes its default.
type Limits struct {
	// UnapprovedLabels caps the labels with no pinned key, no awaited fingerprint, and no forgotten
	// mark. UnapprovedExpiry is how long such a label may be idle before it goes.
	UnapprovedLabels int
	UnapprovedExpiry time.Duration

	// ContactSaveInterval is the least time between two writes made only to save last-contact times.
	ContactSaveInterval time.Duration

	// RegistrationField bounds the machine ID, host, and user of a registration, in bytes.
	// PairingHash bounds the hash a pairing call sends.
	RegistrationField int
	PairingHash       int

	// Registrations are allowed RegistrationSourceBurst at once from one source, then one every
	// RegistrationSourceEvery. All sources together are allowed RegistrationsPerMinute. SourceTable
	// bounds how many source addresses the rate limits remember at once.
	RegistrationSourceBurst int
	RegistrationSourceEvery time.Duration
	RegistrationsPerMinute  int
	SourceTable             int

	// The fields below are declared with their values and not enforced yet.

	ClaimDescription int
	ClaimName        int
	ClaimNames       int
	Claim            int

	// UnapprovedLeases and UnapprovedResults cap the leases and stored results of one unapproved label,
	// and UnapprovedBytes the bytes across both.
	UnapprovedLeases  int
	UnapprovedResults int
	UnapprovedBytes   int

	MirroredField int
	StoredResult  int

	// Every other writing call is allowed WriteSourceBurst at once from one source, then
	// WriteSourcePerSecond.
	WriteSourceBurst     int
	WriteSourcePerSecond int
	WritesPerMinute      int

	PendingAdmissions      int
	PendingAdmissionExpiry time.Duration
	UnfinishedSignIns      int
}

// DefaultLimits are the values a broker runs with.
var DefaultLimits = Limits{
	UnapprovedLabels:    500,
	UnapprovedExpiry:    90 * 24 * time.Hour,
	ContactSaveInterval: time.Hour,
	RegistrationField:   256,
	PairingHash:         128,
	SourceTable:         4096,

	ClaimDescription: 4 << 10,
	ClaimName:        4 << 10,
	ClaimNames:       1024,
	Claim:            256 << 10,

	UnapprovedLeases:  64,
	UnapprovedResults: 64,
	UnapprovedBytes:   256 << 10,

	MirroredField: 4 << 10,
	StoredResult:  64 << 10,

	RegistrationSourceBurst: 50,
	RegistrationSourceEvery: 3 * time.Second,
	RegistrationsPerMinute:  240,
	WriteSourceBurst:        100,
	WriteSourcePerSecond:    10,
	WritesPerMinute:         3000,

	PendingAdmissions:      1000,
	PendingAdmissionExpiry: 30 * 24 * time.Hour,
	UnfinishedSignIns:      10000,
}

// withDefaults fills every zero field from DefaultLimits.
func (l Limits) withDefaults() Limits {
	d := DefaultLimits

	orDefault(&l.UnapprovedLabels, d.UnapprovedLabels)
	orDefault(&l.UnapprovedExpiry, d.UnapprovedExpiry)
	orDefault(&l.ContactSaveInterval, d.ContactSaveInterval)
	orDefault(&l.RegistrationField, d.RegistrationField)
	orDefault(&l.PairingHash, d.PairingHash)
	orDefault(&l.SourceTable, d.SourceTable)
	orDefault(&l.ClaimDescription, d.ClaimDescription)
	orDefault(&l.ClaimName, d.ClaimName)
	orDefault(&l.ClaimNames, d.ClaimNames)
	orDefault(&l.Claim, d.Claim)
	orDefault(&l.UnapprovedLeases, d.UnapprovedLeases)
	orDefault(&l.UnapprovedResults, d.UnapprovedResults)
	orDefault(&l.UnapprovedBytes, d.UnapprovedBytes)
	orDefault(&l.MirroredField, d.MirroredField)
	orDefault(&l.StoredResult, d.StoredResult)
	orDefault(&l.RegistrationSourceBurst, d.RegistrationSourceBurst)
	orDefault(&l.RegistrationSourceEvery, d.RegistrationSourceEvery)
	orDefault(&l.RegistrationsPerMinute, d.RegistrationsPerMinute)
	orDefault(&l.WriteSourceBurst, d.WriteSourceBurst)
	orDefault(&l.WriteSourcePerSecond, d.WriteSourcePerSecond)
	orDefault(&l.WritesPerMinute, d.WritesPerMinute)
	orDefault(&l.PendingAdmissions, d.PendingAdmissions)
	orDefault(&l.PendingAdmissionExpiry, d.PendingAdmissionExpiry)
	orDefault(&l.UnfinishedSignIns, d.UnfinishedSignIns)

	return l
}

func orDefault[T comparable](v *T, def T) {
	var zero T

	if *v == zero {
		*v = def
	}
}
