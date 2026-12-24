// ponytail: kept in memory, so a page reload forgets the ids; keep them in sessionStorage if that duplicates work.
const unaccepted = new Map<string, string>();

/** The id of a submission the control plane has not accepted yet: an unchanged payload keeps it, so sending it again
 * after a lost response does not queue the work twice (#937). */
export function submissionID(payload: object): string {
  const key = JSON.stringify(payload);
  // getRandomValues, not randomUUID, which only secure contexts have: the dashboard may be served over plain HTTP.
  const id = unaccepted.get(key) ?? Array.from(crypto.getRandomValues(new Uint8Array(16)),
    (byte) => byte.toString(16).padStart(2, '0')).join('');
  unaccepted.set(key, id);
  return id;
}

/** Ends a payload's submission, so that sending it again is new work. */
export function forgetSubmission(payload: object) {
  unaccepted.delete(JSON.stringify(payload));
}
