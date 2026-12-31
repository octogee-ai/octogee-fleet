# Contributing

Use the Go version declared in [go.mod](go.mod). Run `gofmt` on changed Go
files, then run `go vet ./...` and `go test ./...`.

Keep each pull request focused and sign off every commit with `git commit -s`.
The DCO check verifies the sign-off on each commit.

Use the [security policy](SECURITY.md) to report vulnerabilities privately.

## Required review check

The required **CuttleCouncil receipt** check on `main` follows the latest PR
commit. A new push needs a fresh review. A green check confirms completion,
including reviews with findings. Resolve those findings and check CI separately.

The local supervisor reviews the operator's ready PRs. For an outside
contribution, coordinate with a maintainer to review the change on a
maintainer-owned PR, preserving authorship and sign-offs. The verifier trusts
the configured publisher's GitHub account only when that account is also
the PR author. The submitted `COMMENTED` review must carry the supervisor summary,
commit ID and hidden marker for that exact SHA. Issue comments and approvals
do not count. GitHub checks are shared by identical commits. Each ready PR
by the operator at that SHA needs a receipt.

After a merge to main, the verifier preserves a successful check only when
every PR listed in the check merged at that exact head and still has a
qualifying review for it. A closed PR cannot create a success. Closing
without merging or reusing the commit in a new PR can retire the shared
check. Checks issued before PR numbers were recorded retire on closure.
The verifier retries a failed GitHub command once during merge verification.
If verification still fails, it withdraws success.

If the check waits, run `cuttlecouncil result octogee-fleet NUMBER` on the
supervisor host and compare `head` with GitHub. Allow delivery to finish for
`pending-post`. For `inspection_required`, inspect the flagged paths locally.
For `incomplete`, read the error and investigate the failed validation. Neither
state is a clean review. Avoid duplicate requests.

A maintainer can run **Verify CuttleCouncil receipts** from Actions on `main`
to reconcile a missing check after a receipt is posted. It also runs hourly.
This reads GitHub metadata and never starts another model review.

For emergencies, repository admins can explicitly bypass this rule when
merging a PR. Approving a PR does not waive the check. The exception does
not allow a direct push past this rule. Record the reason on the PR and
follow up on any missing review.

The rule pins the GitHub Actions app and check name. Another Actions
workflow can use that name. Inspect workflow changes from untrusted PRs
and verify the submitted receipt directly before merging. Two PRs sharing
a commit share GitHub check results until the next reconciliation. Only
the review on the intended PR proves that PR was reviewed.
