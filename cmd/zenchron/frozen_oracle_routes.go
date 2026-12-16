package main

import (
	"errors"
	"net/http"
	"strings"
)

// oracleRepositoryDenied is returned for an unknown oracle and for one in a repository the caller may not touch, so
// the route does not reveal which oracles exist.
const oracleRepositoryDenied = "oracle was not found"

// serveCreateOracle records a draft authored by the signed-in person. An oracle needs an identified author: it is the
// name the independent finalizer must differ from.
func (store *oracleStore) serveCreateOracle(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	if access.user == "" {
		store.refuseAndRecord(w, denialRecord{Operation: "oracle.create", Rule: "identified-user"}, http.StatusForbidden,
			"an identified user is required to author an oracle")
		return
	}
	var input oracleDraftInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if !access.allows(input.Repository) {
		store.refuseAndRecord(w, denialRecord{Operation: "oracle.create", Actor: access.user, Subject: input.CheckID,
			Rule: "repository-access"}, http.StatusForbidden, "this user is not approved for the oracle's repository")
		return
	}
	oracle, err := store.create(access.user, input)
	switch {
	case errors.Is(err, errOracleExists), errors.Is(err, errOracleSuperseded):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errOracleInvalid):
		http.Error(w, "frozen oracle is invalid", http.StatusBadRequest)
	case err != nil:
		http.Error(w, "frozen oracle could not be stored", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusCreated, oracle)
	}
}

// serveFinalizeOracle freezes a draft. Only an administrator of an enforced access policy may, and never the author:
// with no access policy every caller is the operator, so independence could not be shown and nothing is finalized.
func (store *oracleStore) serveFinalizeOracle(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	id := strings.ToLower(r.PathValue("id"))
	if !access.enforced || !access.admin || access.user == "" {
		store.refuseAndRecord(w, denialRecord{Operation: "oracle.finalize", Actor: access.user, Subject: id,
			Rule: "enforced-administrator"}, http.StatusForbidden,
			"finalizing an oracle needs an administrator of an enforced access policy")
		return
	}
	if !validHexID(id) {
		http.Error(w, "oracle id is invalid", http.StatusBadRequest)
		return
	}
	oracle, err := store.finalize(id, access.user)
	switch {
	case errors.Is(err, errOracleNotFound):
		http.Error(w, oracleRepositoryDenied, http.StatusNotFound)
	case errors.Is(err, errOracleFinalized):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errOracleSelfFinalization):
		store.refuseAndRecord(w, denialRecord{Operation: "oracle.finalize", Actor: access.user, Subject: id,
			Rule: "independent-finalizer"}, http.StatusForbidden, err.Error())
	case err != nil:
		http.Error(w, "frozen oracle could not be stored", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, oracle)
	}
}

func (store *oracleStore) serveShowOracle(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	oracle, found := store.get(id)
	if !validHexID(id) || !found || !accessFor(r).allows(oracle.Repository) {
		http.Error(w, oracleRepositoryDenied, http.StatusNotFound)
		return
	}
	// A sensitive oracle is flagged as holding something that must not be shared (a secret, a payload): its bytes and intent
	// are retained for the administrators who decide its fate, and withheld from everyone else with repository access.
	if oracle.current() == dispositionSensitive && !(accessFor(r).enforced && accessFor(r).admin) {
		oracle.Content, oracle.Intent = nil, ""
	}
	writeJSON(w, http.StatusOK, oracle)
}
