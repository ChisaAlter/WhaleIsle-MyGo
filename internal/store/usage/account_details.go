package usage

import (
	"context"
	"whaleisle/internal/accountdetails"
	"whaleisle/internal/accountlogin"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// Every Host binding and account stream frame invalidates pending account reads.
// The Host also returns null when its account grant changes during a request.
func (s *Store) resetAccountDetailsLocked() {
	s.accountEpoch++
	s.accountRead++
	s.details = accountdetails.Empty()
	s.email, s.name, s.plan, s.balanceSummary = "", "", "", ""
}
func (s *Store) refreshAccountDetails(ctx context.Context, client *dsh.Client, epoch uint64, status string) {
	s.mu.Lock()
	if s.client != client || s.accountEpoch != epoch {
		s.unlockPublish()
		return
	}
	s.accountRead++
	read := s.accountRead
	s.details = accountdetails.Empty()
	s.email, s.name, s.plan, s.balanceSummary = "", "", "", ""
	if status != AccountStatusCredentialStored {
		s.unlockPublish()
		s.fire()
		return
	}
	s.details.Profile.Status = accountdetails.Loading
	s.details.Balance.Status = accountdetails.Loading
	s.unlockPublish()
	s.fire()
	s.startAccountDetailFetches(ctx, client, epoch, read, true, true)
}

func (s *Store) refreshMissingAccountDetails(ctx context.Context, client *dsh.Client, epoch uint64) {
	s.mu.Lock()
	if s.client != client || s.accountEpoch != epoch || s.accountStatus != AccountStatusCredentialStored {
		s.unlockPublish()
		return
	}
	needProfile := s.details.Profile.Status == accountdetails.Unknown || s.details.Profile.Status == accountdetails.Failed
	needBalance := s.details.Balance.Status == accountdetails.Unknown || s.details.Balance.Status == accountdetails.Failed
	if !needProfile && !needBalance {
		s.unlockPublish()
		return
	}
	read := s.accountRead
	if needProfile {
		s.details.Profile.Status = accountdetails.Loading
	}
	if needBalance {
		s.details.Balance.Status = accountdetails.Loading
	}
	s.unlockPublish()
	s.fire()
	s.startAccountDetailFetches(ctx, client, epoch, read, needProfile, needBalance)
}

func (s *Store) startAccountDetailFetches(ctx context.Context, client *dsh.Client, epoch, read uint64, fetchProfile, fetchBalance bool) {
	args := map[string]any{"client": accountlogin.ClientMetadata()}
	if fetchProfile {
		go func() {
			var raw api.GetProfileResult
			result := accountdetails.ProfileState{Status: accountdetails.Failed}
			if client.Call(ctx, "account/getProfile", args, &raw) == nil {
				result = accountdetails.ParseProfile(raw)
			}
			s.mu.Lock()
			if s.client != client || s.accountEpoch != epoch || s.accountRead != read {
				s.unlockPublish()
				return
			}
			s.details.Profile = result
			if result.Status == accountdetails.Ready {
				if result.Value.Name != nil {
					s.name = *result.Value.Name
				}
				if result.Value.Contact != nil {
					s.email = *result.Value.Contact
				}
			}
			s.unlockPublish()
			s.fire()
		}()
	}
	if fetchBalance {
		go func() {
			var raw api.GetBalanceResult
			result := accountdetails.BalanceState{Status: accountdetails.Failed}
			if client.Call(ctx, "account/getBalance", args, &raw) == nil {
				result = accountdetails.ParseBalance(raw)
			}
			s.mu.Lock()
			if s.client != client || s.accountEpoch != epoch || s.accountRead != read {
				s.unlockPublish()
				return
			}
			s.details.Balance = result
			s.balanceSummary = result.Summary()
			s.unlockPublish()
			s.fire()
		}()
	}
}
