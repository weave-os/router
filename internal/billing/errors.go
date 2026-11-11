package billing

import "errors"

var ErrInsufficientCredits = errors.New("billing: insufficient credits")

var ErrBalanceRowMissing = errors.New("billing: balance row missing")

// ErrBalanceFloorExceeded means a served request's debit would cross the hard
// organization credit floor and needs reconciliation.
var ErrBalanceFloorExceeded = errors.New("billing: balance floor exceeded")

var ErrPrepaidDebitFailed = errors.New("billing: prepaid debit failed")

var ErrAllowanceSettledBeforeDebit = errors.New("billing: allowance settled before debit failed")

var ErrAllowanceHoldStands = errors.New("billing: allowance hold stands")

var ErrDebitReplayed = errors.New("billing: debit replayed")

var ErrUserMonthlySpendLimitReached = errors.New("billing: engineer monthly spend limit reached")

var ErrSpendLimitCheckUnavailable = errors.New("billing: spend limit check unavailable")
