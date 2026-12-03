package fleetv1

// Rule is a UI preview of the approval outcome; the selected controller decides.
type Rule struct {
	AutoPublish           bool
	NeedsPlatformApproval bool
	SelfApprovalAllowed   bool // audited as self_approved
}

// ApprovalRule previews the outcome: dev publishes itself; prod publishes no-new-access edits and
// escalates the rest to a copilot member, who may approve their own submission.
func ApprovalRule(env Env, escalates bool) Rule {
	switch {
	case env == Dev:
		return Rule{AutoPublish: true}
	case env == Prod && !escalates:
		return Rule{AutoPublish: true}
	case env == Prod:
		return Rule{NeedsPlatformApproval: true, SelfApprovalAllowed: true}
	}
	return Rule{} // unknown environment: nothing is allowed
}
