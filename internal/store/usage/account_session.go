package usage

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
