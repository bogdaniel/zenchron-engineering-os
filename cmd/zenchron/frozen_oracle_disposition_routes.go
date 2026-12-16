package main

import (
	"errors"
	"net/http"
	"strings"
)

// serveDisposeOracle appends a disposition to a finalized oracle. Like finalizing, it needs an administrator of an enforced
// access policy, and the oracle's author is refused: with no policy every caller is the operator and independence could
// not be shown.
func (store *oracleStore) serveDisposeOracle(w http.ResponseWriter, r *http.Request) {
	access := accessFor(r)
	if !access.enforced || !access.admin || access.user == "" {
		http.Error(w, "setting an oracle's disposition needs an administrator of an enforced access policy", http.StatusForbidden)
		return
	}
	id := strings.ToLower(r.PathValue("id"))
	if !validHexID(id) {
		http.Error(w, "oracle id is invalid", http.StatusBadRequest)
		return
	}
	var input oracleDispositionInput
	if !decodeJSONBody(w, r, &input) {
		return
	}
	oracle, err := store.dispose(id, access.user, input)
	switch {
	case errors.Is(err, errOracleNotFound):
		http.Error(w, oracleRepositoryDenied, http.StatusNotFound)
	case errors.Is(err, errOracleInvalid):
		http.Error(w, "oracle disposition is invalid", http.StatusBadRequest)
	case errors.Is(err, errOracleSelfDisposition):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, errOracleNotFinalized), errors.Is(err, errOracleDispositionFinal), errors.Is(err, errOracleDispositionLimit):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, "oracle disposition could not be stored", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, oracle)
	}
}
