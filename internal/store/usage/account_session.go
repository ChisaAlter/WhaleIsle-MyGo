package usage

import (
	"context"

	"whaleisle/internal/accountdetails"
	"whaleisle/internal/dsh/api"
)

// AccountStatusCredentialStored is the Host account service's only status that
// proves a DeepSeek account session exists.
const AccountStatusCredentialStored = "credential-stored"

// AccountStatusSignedIn reports whether one Host account status proves a
// DeepSeek account session.
func AccountStatusSignedIn(status string) bool {
	return status == AccountStatusCredentialStored
}

// AccountSignedIn reports whether the account service itself proves a DeepSeek
// session. Provider and model API keys live outside ViewState and never count;
// empty, signed-out, or unknown account states fail closed.
func AccountSignedIn(v ViewState) bool {
	return AccountStatusSignedIn(v.AccountStatus)
}

// RefreshAccountSession revalidates only account/getState (and reconnects a
// broken account stream) without wiping already loaded profile/balance details
// or re-running unrelated usage statistics and job-list RPCs. A transient
// getState failure preserves the last committed session state rather than
// flipping a signed-in menu to signed-out.
func (s *Store) RefreshAccountSession(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	client := s.client
	if client == nil {
		s.unlockPublish()
		return
	}
	attachGen := s.attachL.Generation()
	startEpoch := s.accountEpoch
	restartWatch := s.accountStreamErr != nil && s.mux != nil
	s.unlockPublish()
	if restartWatch {
		s.WatchAccount(ctx)
	}

	go func() {
		var view api.AccountView
		if err := client.Call(ctx, "account/getState", nil, &view); err != nil {
			return
		}
		s.mu.Lock()
		if ctx.Err() != nil || s.client != client || s.attachL.Generation() != attachGen || s.accountEpoch != startEpoch {
			s.unlockPublish()
			return
		}
		prevStatus := s.accountStatus
		prevAttemptID := s.attemptID
		effectiveStatus := view.Status
		if effectiveStatus == "" {
			effectiveStatus = prevStatus
		}
		statusChanged := prevStatus != effectiveStatus
		newSucceededAttempt := view.Attempt.Phase == "succeeded" && view.Attempt.Id != prevAttemptID
		fullDetailsReset := effectiveStatus != AccountStatusCredentialStored || statusChanged || newSucceededAttempt
		fetchMissingOnly := !fullDetailsReset && effectiveStatus == AccountStatusCredentialStored &&
			(s.details.Profile.Status == accountdetails.Unknown || s.details.Profile.Status == accountdetails.Failed ||
				s.details.Balance.Status == accountdetails.Unknown || s.details.Balance.Status == accountdetails.Failed)

		nextAttemptErr := ""
		if view.Attempt.ErrorCode != nil {
			nextAttemptErr = *view.Attempt.ErrorCode
		}
		nextAuthorizeURL := ""
		if view.Attempt.AuthorizeUrl != nil {
			nextAuthorizeURL = *view.Attempt.AuthorizeUrl
		}
		nextUsageURL := s.usageURL
		if view.Links.UsageUrl != "" {
			nextUsageURL = view.Links.UsageUrl
		}
		nextTopUpURL := s.topUpURL
		if view.Links.TopUpUrl != "" {
			nextTopUpURL = view.Links.TopUpUrl
		}

		changed := fullDetailsReset ||
			s.err != nil ||
			s.accountStatus != effectiveStatus ||
			s.usageURL != nextUsageURL ||
			s.topUpURL != nextTopUpURL ||
			s.attemptPhase != view.Attempt.Phase ||
			s.attemptID != view.Attempt.Id ||
			s.attemptErrorCode != nextAttemptErr ||
			s.authorizeURL != nextAuthorizeURL

		if fullDetailsReset {
			s.resetAccountDetailsLocked()
		}
		epoch := s.accountEpoch
		s.err = nil
		if view.Status != "" {
			s.accountStatus = view.Status
		}
		s.usageURL = nextUsageURL
		s.topUpURL = nextTopUpURL
		s.attemptPhase = view.Attempt.Phase
		s.attemptID = view.Attempt.Id
		s.attemptErrorCode = nextAttemptErr
		s.authorizeURL = nextAuthorizeURL

		credentialsChanged := (statusChanged &&
			(effectiveStatus == AccountStatusCredentialStored || prevStatus == AccountStatusCredentialStored)) ||
			(newSucceededAttempt && effectiveStatus == AccountStatusCredentialStored)
		onCredentialsChanged := s.onCredentialsChanged
		s.unlockPublish()
		if changed {
			s.fire()
		}
		if fullDetailsReset && effectiveStatus == AccountStatusCredentialStored {
			s.refreshAccountDetails(ctx, client, epoch, effectiveStatus)
		} else if fetchMissingOnly {
			s.refreshMissingAccountDetails(ctx, client, epoch)
		}
		if credentialsChanged && onCredentialsChanged != nil {
			onCredentialsChanged(effectiveStatus)
		}
	}()
}
