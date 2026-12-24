package broker

import (
	"container/list"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"sync"
	"time"

	"github.com/space-armada/nitipan/internal/oidc"
)

// SignInManager handles OIDC sign-in flows with state management.
//
// A sign-in needs no login to start, so the ones it holds are capped. At the cap the oldest unfinished one
// goes. A finished one has shown its form to an admitted person, so it goes only when none is unfinished,
// and a flood of starts cannot take the form away.
type SignInManager struct {
	oidcClient *oidc.Client
	broker     *Broker

	// mu guards the four below. The broker's lock is never held or taken under it.
	//
	// order holds every sign-in and unfinished those with no form yet, both oldest start first. states
	// finds one by the state its callback sends back, and tokens one by the hash of its form token.
	//
	// Only removeLocked drops a sign-in, so the four never disagree.
	mu         sync.Mutex
	order      *list.List
	unfinished *list.List
	states     map[string]*pendingAction
	tokens     map[[sha256.Size]byte]*pendingAction
}

// pendingAction tracks one OIDC round trip.
type pendingAction struct {
	action    string
	state     string
	nonce     string
	verifier  string
	claims    *oidc.Claims
	tokenHash [sha256.Size]byte
	createdAt time.Time

	// inOrder is the sign-in's place in order. inUnfinished is its place in unfinished, and nil once a
	// callback has given it a token.
	inOrder      *list.Element
	inUnfinished *list.Element

	// exchanging is set while a callback trades its code.
	exchanging bool
}

const actionExpiry = 15 * time.Minute

var errUnknownState = errors.New("invalid or expired state")

// pendingAt returns the sign-in at el. Neither list holds anything else.
func pendingAt(el *list.Element) *pendingAction {
	pa, _ := el.Value.(*pendingAction)

	return pa
}

// NewSignInManager creates a sign-in manager.
func NewSignInManager(broker *Broker, oidcClient *oidc.Client) *SignInManager {
	return &SignInManager{
		oidcClient: oidcClient,
		broker:     broker,
		order:      list.New(),
		unfinished: list.New(),
		states:     map[string]*pendingAction{},
		tokens:     map[[sha256.Size]byte]*pendingAction{},
	}
}

func (sm *SignInManager) expired(pa *pendingAction) bool {
	return sm.broker.cfg.Now().Sub(pa.createdAt) > actionExpiry
}

func (sm *SignInManager) removeLocked(pa *pendingAction) {
	sm.order.Remove(pa.inOrder)
	delete(sm.states, pa.state)
	delete(sm.tokens, pa.tokenHash)

	if pa.inUnfinished != nil {
		sm.unfinished.Remove(pa.inUnfinished)
	}
}

// pruneLocked drops the expired sign-ins at the old end.
//
// A backward step of the clock can leave an expired one behind a newer one. It stays until it reaches that
// end, and is refused if it is used.
func (sm *SignInManager) pruneLocked() {
	// The next entry is read before the removal, so a failed removal cannot repeat the loop.
	for el := sm.order.Front(); el != nil && sm.expired(pendingAt(el)); {
		next := el.Next()
		sm.removeLocked(pendingAt(el))
		el = next
	}
}

// evictLocked drops one sign-in to make room. The oldest unfinished one goes, and the oldest of all when
// every one has finished.
func (sm *SignInManager) evictLocked() {
	el := sm.unfinished.Front()
	if el == nil {
		el = sm.order.Front()
	}

	sm.removeLocked(pendingAt(el))
}

func (sm *SignInManager) prune() {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	sm.pruneLocked()
}

// drop forgets the sign-in of a callback that leads to no form.
func (sm *SignInManager) drop(state string) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if pa, ok := sm.states[state]; ok {
		sm.removeLocked(pa)
	}
}

// StartAction initiates an OIDC flow for an action.
func (sm *SignInManager) StartAction(action string) (authURL string, err error) {
	state := oidc.GenerateState()
	nonce := oidc.GenerateNonce()
	verifier := oidc.GeneratePKCEVerifier()

	// Building the URL may wait on the provider, so it comes before the sign-in takes a place.
	authURL, err = sm.oidcClient.AuthorizationURL(state, nonce, verifier)
	if err != nil {
		return "", err
	}

	sm.mu.Lock()
	defer sm.mu.Unlock()

	sm.pruneLocked()

	// Every sign-in is added here, under this lock, so one eviction is enough to stay at the cap.
	if sm.order.Len() >= sm.broker.cfg.Limits.UnfinishedSignIns {
		sm.evictLocked()
	}

	pa := &pendingAction{
		action:    action,
		state:     state,
		nonce:     nonce,
		verifier:  verifier,
		createdAt: sm.broker.cfg.Now(),
	}
	pa.inOrder = sm.order.PushBack(pa)
	pa.inUnfinished = sm.unfinished.PushBack(pa)
	sm.states[state] = pa

	return authURL, nil
}

// HandleCallback processes the OIDC callback and returns a single-use token.
func (sm *SignInManager) HandleCallback(ctx context.Context, state, code string) (token string, action string, claims *oidc.Claims, err error) {
	pa, err := sm.claimState(state)
	if err != nil {
		return "", "", nil, err
	}

	claims, err = sm.oidcClient.Exchange(ctx, code, pa.verifier, pa.nonce)

	sm.mu.Lock()
	defer sm.mu.Unlock()

	pa.exchanging = false

	if err != nil {
		return "", "", nil, err
	}

	// The cap or the expiry may have taken the sign-in while the provider answered.
	if sm.states[state] != pa {
		return "", "", nil, errUnknownState
	}

	token = generateToken()

	pa.claims = claims
	pa.tokenHash = sha256.Sum256([]byte(token))
	sm.tokens[pa.tokenHash] = pa
	sm.unfinished.Remove(pa.inUnfinished)
	pa.inUnfinished = nil

	return token, pa.action, claims, nil
}

// claimState takes the sign-in under state for one code exchange, so a second callback with the same state
// is refused while the first one waits on the provider.
func (sm *SignInManager) claimState(state string) (*pendingAction, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	pa, ok := sm.states[state]
	if !ok {
		return nil, errUnknownState
	}

	if sm.expired(pa) {
		sm.removeLocked(pa)

		return nil, errUnknownState
	}

	if pa.inUnfinished == nil || pa.exchanging {
		return nil, errors.New("state already used")
	}

	pa.exchanging = true

	return pa, nil
}

// ConsumeToken validates and consumes a single-use token, returning the claims and action.
//
// A submit needs no login, so the token is looked up by its hash and never compared against every sign-in
// held.
func (sm *SignInManager) ConsumeToken(token string) (action string, claims *oidc.Claims, err error) {
	hash := sha256.Sum256([]byte(token))

	sm.mu.Lock()
	defer sm.mu.Unlock()

	pa, ok := sm.tokens[hash]
	if !ok {
		return "", nil, errors.New("invalid token")
	}

	sm.removeLocked(pa)

	if sm.expired(pa) {
		return "", nil, errors.New("token expired")
	}

	return pa.action, pa.claims, nil
}

func generateToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}

	return hex.EncodeToString(b)
}

// handleSignInPage serves the main sign-in page.
// Only broker.go calls this handler.
func (b *Broker) handleSignInPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	tmpl := template.Must(template.New("signin").Parse(signInPageHTML))
	if err := tmpl.Execute(w, nil); err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
	}
}

// handleBindLabel initiates the bind action.
// Only broker.go calls this handler.
func (b *Broker) handleBindLabel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if b.signInMgr == nil {
		http.Error(w, "OIDC not configured", http.StatusServiceUnavailable)

		return
	}

	b.startAction(w, r, "bind")
}

// handleCallback processes the OIDC callback and either presents a bind form
// or records a pending admission for unadmitted users.
// Only broker.go calls this handler.
func (b *Broker) handleCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")

	if code == "" || state == "" {
		http.Error(w, "Missing code or state", http.StatusBadRequest)

		return
	}

	token, action, claims, err := b.signInMgr.HandleCallback(r.Context(), state, code)
	if err != nil {
		http.Error(w, fmt.Sprintf("Sign-in failed: %v", err), http.StatusUnauthorized)

		return
	}

	issuerSub := claims.Issuer + "\x00" + claims.Subject

	b.mu.Lock()
	userID, admitted := b.store.Data().IssuerSubs[issuerSub]
	b.mu.Unlock()

	if !admitted {
		// They get no form, so their sign-in gives up its place.
		b.signInMgr.drop(state)

		err := b.RecordPendingAdmission(claims.Issuer, claims.Subject, claims.Email, b.cfg.Now())
		if err != nil && !errors.Is(err, ErrAdmissionTooLong) {
			http.Error(w, "Failed to record pending admission", http.StatusInternalServerError)

			return
		}

		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		tmpl := template.Must(template.New("pending").Parse(pendingAdmissionHTML))
		data := pendingAdmissionData{Issuer: claims.Issuer, Sub: claims.Subject, Email: claims.Email, Recorded: err == nil}

		if err := tmpl.Execute(w, data); err != nil {
			http.Error(w, "Internal error", http.StatusInternalServerError)
		}

		return
	}

	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	tmpl := template.Must(template.New("action").Parse(actionFormHTML))
	data := struct {
		Action string
		Token  string
		Email  string
		UserID string
	}{
		Action: action,
		Token:  token,
		Email:  claims.Email,
		UserID: userID,
	}

	if err := tmpl.Execute(w, data); err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
	}
}

// pendingAdmissionData is what the page shows a person nobody admitted. The identity provider chose the
// text, so the page renders it as element text only, and builds no command from it.
type pendingAdmissionData struct {
	Issuer string
	Sub    string
	Email  string

	// Recorded is false when the broker did not list the sign-in for the owner.
	Recorded bool
}

// handleBindSubmit processes the bind form submission.
// The form token is single-use and consumed by ConsumeToken.
// Only broker.go calls this handler.
func (b *Broker) handleBindSubmit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)

		return
	}

	token := r.FormValue("token")
	label := r.FormValue("label")
	code := r.FormValue("code")

	if token == "" || label == "" || code == "" {
		http.Error(w, "Missing required fields", http.StatusBadRequest)

		return
	}

	action, claims, err := b.signInMgr.ConsumeToken(token)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid token: %v", err), http.StatusUnauthorized)

		return
	}

	if action != "bind" {
		http.Error(w, "Token not for bind action", http.StatusBadRequest)

		return
	}

	user, err := b.BindPaired(claims.Issuer, claims.Subject, label, code, b.cfg.Now())

	switch {
	case errors.Is(err, ErrNotAdmitted):
		http.Error(w, "User not admitted", http.StatusForbidden)

		return
	case errors.Is(err, ErrWrongPairingCode), errors.Is(err, ErrPairingLocked), errors.Is(err, ErrPairedKeyGone):
		http.Error(w, err.Error(), http.StatusUnauthorized)

		return
	case errors.Is(err, ErrAlreadyPinned):
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	case err != nil:
		http.Error(w, fmt.Sprintf("Failed to bind label: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	tmpl := template.Must(template.New("success").Parse(successHTML))
	data := struct {
		Label string
		Email string
	}{
		Label: label,
		Email: user.Email,
	}

	if err := tmpl.Execute(w, data); err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
	}
}

func (b *Broker) handleGrantDelegation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if b.signInMgr == nil {
		http.Error(w, "OIDC not configured", http.StatusServiceUnavailable)

		return
	}

	b.startAction(w, r, "grant")
}

func (b *Broker) handleRevokeDelegation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if b.signInMgr == nil {
		http.Error(w, "OIDC not configured", http.StatusServiceUnavailable)

		return
	}

	b.startAction(w, r, "revoke")
}

func (b *Broker) handleGrantSubmit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)

		return
	}

	token := r.FormValue("token")
	label := r.FormValue("label")

	if token == "" || label == "" {
		http.Error(w, "Missing required fields", http.StatusBadRequest)

		return
	}

	action, claims, err := b.signInMgr.ConsumeToken(token)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid token: %v", err), http.StatusUnauthorized)

		return
	}

	if action != "grant" {
		http.Error(w, "Token not for grant action", http.StatusBadRequest)

		return
	}

	user, err := b.GrantDelegation(claims.Issuer, claims.Subject, label, b.cfg.Now())

	switch {
	case errors.Is(err, ErrNotAdmitted):
		http.Error(w, "User not admitted", http.StatusForbidden)

		return
	case errors.Is(err, ErrUnknownLabel):
		http.Error(w, err.Error(), http.StatusNotFound)

		return
	case err != nil:
		http.Error(w, fmt.Sprintf("Failed to grant delegation: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	tmpl := template.Must(template.New("grant-success").Parse(grantSuccessHTML))
	data := struct {
		Label string
		Email string
	}{
		Label: label,
		Email: user.Email,
	}

	if err := tmpl.Execute(w, data); err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
	}
}

func (b *Broker) handleRevokeSubmit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)

		return
	}

	token := r.FormValue("token")
	label := r.FormValue("label")

	if token == "" || label == "" {
		http.Error(w, "Missing required fields", http.StatusBadRequest)

		return
	}

	action, claims, err := b.signInMgr.ConsumeToken(token)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid token: %v", err), http.StatusUnauthorized)

		return
	}

	if action != "revoke" {
		http.Error(w, "Token not for revoke action", http.StatusBadRequest)

		return
	}

	user, err := b.RevokeDelegation(claims.Issuer, claims.Subject, label)
	if errors.Is(err, ErrNotAdmitted) {
		http.Error(w, "User not admitted", http.StatusForbidden)

		return
	}

	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to revoke delegation: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	tmpl := template.Must(template.New("revoke-success").Parse(revokeSuccessHTML))
	data := struct {
		Label string
		Email string
	}{
		Label: label,
		Email: user.Email,
	}

	if err := tmpl.Execute(w, data); err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
	}
}

// Page actions for mail grants. Each runs its own OIDC round trip, as a delegation does.
const (
	actionMailGrant  = "mail-grant"
	actionMailRevoke = "mail-revoke"
)

func (b *Broker) handleStartMailGrant(w http.ResponseWriter, r *http.Request) {
	b.startAction(w, r, actionMailGrant)
}

func (b *Broker) handleStartMailRevoke(w http.ResponseWriter, r *http.Request) {
	b.startAction(w, r, actionMailRevoke)
}

// startAction begins an action's OIDC round trip. The parameters of the action are never read here, so
// nothing sent before the sign-in is acted on, shown, or prefilled.
func (b *Broker) startAction(w http.ResponseWriter, r *http.Request, action string) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if b.signInMgr == nil {
		http.Error(w, "OIDC not configured", http.StatusServiceUnavailable)

		return
	}

	authURL, err := b.signInMgr.StartAction(action)
	if err != nil {
		b.cfg.Logger.Warn("starting a sign-in", "action", action, "error", err)
		http.Error(w, "The identity provider cannot be reached. Try again later", http.StatusServiceUnavailable)

		return
	}

	http.Redirect(w, r, authURL, http.StatusFound)
}

func (b *Broker) handleMailGrantSubmit(w http.ResponseWriter, r *http.Request) {
	b.mailGrantSubmit(w, r, actionMailGrant, b.GrantMail, mailGrantSuccessHTML)
}

func (b *Broker) handleMailRevokeSubmit(w http.ResponseWriter, r *http.Request) {
	revoke := func(issuer, sub, label string, _ time.Time) (UserRecord, UserRecord, error) {
		return b.RevokeMail(issuer, sub, label)
	}

	b.mailGrantSubmit(w, r, actionMailRevoke, revoke, mailRevokeSuccessHTML)
}

// mailGrantSubmit takes the form rendered after an action's callback. The single-use token ties it to
// that round trip, and the signer's admission is checked under the change's own lock.
func (b *Broker) mailGrantSubmit(w http.ResponseWriter, r *http.Request, want string,
	change func(issuer, sub, senderLabel string, now time.Time) (UserRecord, UserRecord, error), page string,
) {
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)

		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)

		return
	}

	token := r.FormValue("token")
	userLabel := r.FormValue("user_label")

	if token == "" || userLabel == "" {
		http.Error(w, "Missing required fields", http.StatusBadRequest)

		return
	}

	action, claims, err := b.signInMgr.ConsumeToken(token)
	if err != nil {
		http.Error(w, fmt.Sprintf("Invalid token: %v", err), http.StatusUnauthorized)

		return
	}

	if action != want {
		http.Error(w, "Token not for this action", http.StatusBadRequest)

		return
	}

	granter, sender, err := change(claims.Issuer, claims.Subject, userLabel, b.cfg.Now())

	switch {
	case errors.Is(err, ErrNotAdmitted):
		http.Error(w, "User not admitted", http.StatusForbidden)

		return
	case errors.Is(err, ErrUnknownUserLabel), errors.Is(err, ErrSelfGrant):
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	case err != nil:
		http.Error(w, fmt.Sprintf("Failed to change the mail grant: %v", err), http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	tmpl := template.Must(template.New("mail-grant-success").Parse(page))
	data := struct {
		Sender string
		Email  string
	}{
		Sender: sender.UserLabel,
		Email:  granter.Email,
	}

	if err := tmpl.Execute(w, data); err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
	}
}

const signInPageHTML = `<!DOCTYPE html>
<html>
<head>
    <title>nitipan Sign In</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
        button { padding: 10px 20px; font-size: 16px; margin: 10px 5px; }
    </style>
</head>
<body>
    <h1>nitipan Broker Sign In</h1>
    <p>Choose an action:</p>
    <form method="POST" action="/bind">
        <button type="submit">Bind a Label</button>
    </form>
    <form method="POST" action="/grant">
        <button type="submit">Grant Delegation</button>
    </form>
    <form method="POST" action="/revoke">
        <button type="submit">Revoke Delegation</button>
    </form>
    <form method="POST" action="/mail-grant">
        <button type="submit">Grant Mail From a User</button>
    </form>
    <form method="POST" action="/mail-revoke">
        <button type="submit">Revoke Mail From a User</button>
    </form>
</body>
</html>`

const actionFormHTML = `<!DOCTYPE html>
<html>
<head>
    <title>{{if eq .Action "bind"}}Bind Label{{else if eq .Action "grant"}}Grant Delegation{{else if eq .Action "revoke"}}Revoke Delegation{{else if eq .Action "mail-grant"}}Grant Mail{{else if eq .Action "mail-revoke"}}Revoke Mail{{end}}</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
        input { padding: 8px; margin: 5px 0; width: 100%; box-sizing: border-box; }
        button { padding: 10px 20px; font-size: 16px; margin-top: 10px; }
        .info { background: #f0f0f0; padding: 10px; margin: 10px 0; }
    </style>
</head>
<body>
    <h1>{{if eq .Action "bind"}}Bind Label{{else if eq .Action "grant"}}Grant Delegation{{else if eq .Action "revoke"}}Revoke Delegation{{else if eq .Action "mail-grant"}}Grant Mail{{else if eq .Action "mail-revoke"}}Revoke Mail{{end}}</h1>
    <div class="info">
        <p>Signed in as: {{.Email}}</p>
        <p>User ID: {{.UserID}}</p>
    </div>
    {{if eq .Action "bind"}}
    <p>Enter the label and pairing code shown on your machine:</p>
    <form method="POST" action="/bind-submit">
        <input type="hidden" name="token" value="{{.Token}}">
        <label>Label:</label>
        <input type="text" name="label" placeholder="e.g. alpha-bravo-charlie-delta" required>
        <label>Pairing Code:</label>
        <input type="text" name="code" placeholder="e.g. word-word-word-word" required>
        <p><strong>You are binding this label to your user.</strong></p>
        <button type="submit">Confirm Bind</button>
    </form>
    {{else if eq .Action "grant"}}
    <p>Enter the label to delegate to:</p>
    <form method="POST" action="/grant-submit">
        <input type="hidden" name="token" value="{{.Token}}">
        <label>Label:</label>
        <input type="text" name="label" placeholder="e.g. alpha-bravo-charlie-delta" required>
        <p><strong>You are granting this label permission to claim in your user reach.</strong></p>
        <button type="submit">Confirm Grant</button>
    </form>
    {{else if eq .Action "revoke"}}
    <p>Enter the label to revoke delegation from:</p>
    <form method="POST" action="/revoke-submit">
        <input type="hidden" name="token" value="{{.Token}}">
        <label>Label:</label>
        <input type="text" name="label" placeholder="e.g. alpha-bravo-charlie-delta" required>
        <p><strong>You are revoking this label's permission to claim in your user reach. Its leases held for you will be ended.</strong></p>
        <button type="submit">Confirm Revoke</button>
    </form>
    {{else if eq .Action "mail-grant"}}
    <p>Enter the user label of the user whose mail you accept:</p>
    <form method="POST" action="/mail-grant-submit">
        <input type="hidden" name="token" value="{{.Token}}">
        <label>User label:</label>
        <input type="text" name="user_label" placeholder="e.g. word-word-word-word" required>
        <p><strong>You are letting this user's sessions mail yours. A first message reaches only a session of yours that holds a shared lease. Replies within its conversation reach the session that sent you mail.</strong></p>
        <button type="submit">Confirm Grant</button>
    </form>
    {{else if eq .Action "mail-revoke"}}
    <p>Enter the user label of the user whose mail you no longer accept:</p>
    <form method="POST" action="/mail-revoke-submit">
        <input type="hidden" name="token" value="{{.Token}}">
        <label>User label:</label>
        <input type="text" name="user_label" placeholder="e.g. word-word-word-word" required>
        <p><strong>You are revoking this user's mail grant. Every later message of its conversations, replies included, comes back to its sender.</strong></p>
        <button type="submit">Confirm Revoke</button>
    </form>
    {{end}}
</body>
</html>`

const successHTML = `<!DOCTYPE html>
<html>
<head>
    <title>Success</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
    </style>
</head>
<body>
    <h1>Success</h1>
    <p>Label {{.Label}} bound to {{.Email}}.</p>
</body>
</html>`

const pendingAdmissionHTML = `<!DOCTYPE html>
<html>
<head>
    <title>Pending Admission</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
        dt { font-weight: bold; }
        dd { margin: 0 0 10px; overflow-wrap: anywhere; white-space: pre-wrap; }
    </style>
</head>
<body>
    <h1>Pending Admission</h1>
    {{if .Recorded}}
    <p>Your sign-in was recorded. Ask the broker owner to admit you.</p>
    <p>The owner may need these values:</p>
    {{else}}
    <p>This sign-in was not listed for the broker owner, because a value below is too long.</p>
    <p>Give the owner these values, and ask them to admit you:</p>
    {{end}}
    <dl>
        <dt>Issuer</dt>
        <dd>{{.Issuer}}</dd>
        <dt>Sub</dt>
        <dd>{{.Sub}}</dd>
        <dt>Email</dt>
        <dd>{{.Email}}</dd>
    </dl>
</body>
</html>`

const grantSuccessHTML = `<!DOCTYPE html>
<html>
<head>
    <title>Success</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
    </style>
</head>
<body>
    <h1>Success</h1>
    <p>Delegation granted to {{.Label}} for {{.Email}}.</p>
</body>
</html>`

const revokeSuccessHTML = `<!DOCTYPE html>
<html>
<head>
    <title>Success</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
    </style>
</head>
<body>
    <h1>Success</h1>
    <p>Delegation revoked from {{.Label}} for {{.Email}}.</p>
</body>
</html>`

const mailGrantSuccessHTML = `<!DOCTYPE html>
<html>
<head>
    <title>Success</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
    </style>
</head>
<body>
    <h1>Success</h1>
    <p>{{.Email}} now accepts mail from user {{.Sender}}.</p>
</body>
</html>`

const mailRevokeSuccessHTML = `<!DOCTYPE html>
<html>
<head>
    <title>Success</title>
    <style>
        body { font-family: sans-serif; max-width: 600px; margin: 50px auto; padding: 20px; }
    </style>
</head>
<body>
    <h1>Success</h1>
    <p>{{.Email}} no longer accepts mail from user {{.Sender}}.</p>
</body>
</html>`
