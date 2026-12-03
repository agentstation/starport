package apikey

// AccountSession is the key a verified identity grant runs as in one account.
// The caller supplies the scopes, which the user's role decides; this
// package does not know roles. It never represents a bearer credential.
func AccountSession(userID, subject, accountID string, scopes []string) APIKey {
	return APIKey{ID: "session:" + userID, Name: "account-session", Hash: subject, AccountID: accountID, Scopes: append([]string(nil), scopes...), Active: true}
}
