package accountrecords

// ErrorDomain is the google.rpc.ErrorInfo domain every records error carries.
const ErrorDomain = errorDomain

// The reasons the service reports.
const (
	ReasonInvalidCollection   Reason = "INVALID_COLLECTION"
	ReasonInvalidKey          Reason = "INVALID_KEY"
	ReasonValueTooLarge       Reason = "VALUE_TOO_LARGE"
	ReasonIdempotencyConflict Reason = "IDEMPOTENCY_CONFLICT"
	ReasonNoDelegation        Reason = "NO_DELEGATION"
	ReasonDelegationRefused   Reason = "DELEGATION_REFUSED"
	ReasonNotFound            Reason = "NOT_FOUND"
	ReasonSubmitTimeout       Reason = "SUBMIT_TIMEOUT"
	ReasonNodeCatchingUp      Reason = "NODE_CATCHING_UP"
	ReasonStoreHalted         Reason = "STORE_HALTED"
	ReasonInvalidOrder        Reason = "INVALID_ORDER"
	ReasonInvalidRun          Reason = "INVALID_RUN"
	ReasonInvalidLease        Reason = "INVALID_LEASE"
	ReasonChainSizeLimit      Reason = "CHAIN_SIZE_LIMIT"
	ReasonFeatureNotActive    Reason = "FEATURE_NOT_ACTIVE"
	ReasonVersionMismatch     Reason = "VERSION_MISMATCH"
	ReasonAccountDeleted      Reason = "ACCOUNT_DELETED"
	ReasonRunClaimStale       Reason = "RUN_CLAIM_STALE"
	ReasonRunFenced           Reason = "RUN_FENCED"
	ReasonRunStepCommitted    Reason = "RUN_STEP_COMMITTED"
	ReasonRunStepGap          Reason = "RUN_STEP_GAP"
	ReasonLeaseHeld           Reason = "LEASE_HELD"
	ReasonLeaseNotHeld        Reason = "LEASE_NOT_HELD"
)

// The google.rpc.ErrorInfo metadata keys. Integers are decimal, hashes lowercase hex and times
// RFC 3339 UTC.
const (
	MetadataCurrentVersion        = "current_version"         // VERSION_MISMATCH; 0 means absent
	MetadataRecordedStep          = "recorded_step"           // RUN_STEP_COMMITTED, RUN_STEP_GAP
	MetadataRecordedPayloadSHA256 = "recorded_payload_sha256" // RUN_STEP_COMMITTED
	MetadataExpiresAt             = "expires_at"              // LEASE_HELD
)
