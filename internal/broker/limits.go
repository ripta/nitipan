package broker

import (
	"time"

	"github.com/space-armada/nitipan/internal/wire"
)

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

	// RegistrationField bounds the machine ID, host, user, and node version of a registration, in bytes.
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

	// The size limits bound the text the broker stores from any node, approved ones included. Each counts
	// the bytes of the decoded text, except Claim and StoredResult, which count marshaled JSON.
	//
	// ClaimDescription, ClaimName, and ClaimNames bound a claim's description, each path in it, and how
	// many entries it names. EntryRoots and RootLength bound the root commits of one entry. Claim bounds
	// the whole claim. HolderField bounds each text field that names a holder, a user, or a sending agent.
	// LeaseID bounds an anchor and a mirrored lease's ID. MirroredField bounds each other text field of a
	// mirrored lease. MailReason bounds the reason of a mail ack, which is cut and not refused.
	ClaimDescription int
	ClaimName        int
	ClaimNames       int
	EntryRoots       int
	RootLength       int
	Claim            int
	HolderField      int
	LeaseID          int
	MirroredField    int
	MailReason       int

	// StoredResult bounds the result the broker keeps for a retry. The first answer is never cut.
	StoredResult int

	// UnapprovedLeases and UnapprovedResults cap the leases and stored results of one label with no
	// pinned key, and UnapprovedBytes the bytes across both.
	UnapprovedLeases  int
	UnapprovedResults int
	UnapprovedBytes   int

	// Every other writing call is allowed WriteSourceBurst at once from one source, then
	// WriteSourcePerSecond.
	WriteSourceBurst     int
	WriteSourcePerSecond int
	WritesPerMinute      int

	// PendingAdmissions caps the people recorded as waiting for admission.
	PendingAdmissions int

	// PendingAdmissionExpiry is how long after their first sign-in such a record stays.
	PendingAdmissionExpiry time.Duration

	// AdmissionField bounds the issuer, sub, and email of such a record, in bytes each.
	AdmissionField int

	// UnfinishedSignIns caps the sign-ins the broker holds in memory, a finished one whose form is not yet
	// submitted included.
	UnfinishedSignIns int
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
	EntryRoots:       256,
	RootLength:       64,
	Claim:            32 << 10,
	HolderField:      wire.MaxHolderField,
	LeaseID:          64,
	MirroredField:    4 << 10,
	MailReason:       256,
	StoredResult:     64 << 10,

	UnapprovedLeases:  64,
	UnapprovedResults: 1024,
	UnapprovedBytes:   256 << 10,

	RegistrationSourceBurst: 50,
	RegistrationSourceEvery: 3 * time.Second,
	RegistrationsPerMinute:  240,
	WriteSourceBurst:        100,
	WriteSourcePerSecond:    10,
	WritesPerMinute:         3000,

	PendingAdmissions:      1000,
	PendingAdmissionExpiry: 30 * 24 * time.Hour,
	AdmissionField:         256,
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
	orDefault(&l.EntryRoots, d.EntryRoots)
	orDefault(&l.RootLength, d.RootLength)
	orDefault(&l.Claim, d.Claim)
	orDefault(&l.HolderField, d.HolderField)
	orDefault(&l.LeaseID, d.LeaseID)
	orDefault(&l.MailReason, d.MailReason)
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
	orDefault(&l.AdmissionField, d.AdmissionField)
	orDefault(&l.UnfinishedSignIns, d.UnfinishedSignIns)

	return l
}

func orDefault[T comparable](v *T, def T) {
	var zero T

	if *v == zero {
		*v = def
	}
}
