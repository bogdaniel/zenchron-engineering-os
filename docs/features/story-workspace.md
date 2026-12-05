# Story workspace

A Story is a product-scoped discovery record (#621): the client's own words, follow-up questions and answers,
decisions, assumptions and attachment references, kept exactly as recorded. Entries are append-only, so later AI
interpretation (#622) can cite them but never replace them. Stories live in the Product Workspace **Stories** tab in
Live; Mock has no Stories tab and does not fabricate discovery records.

## Feature diagram

```mermaid
flowchart LR
  Owner[Product owner] --> Tab["Stories tab · WorkspaceStories.tsx<br/>Live only"]
  Tab -->|"GET /api/v1/products/{id}/stories"| API[Go control plane · stories.go]
  Tab -->|"POST /api/v1/products/{id}/stories"| API
  Tab -->|"POST /api/v1/stories/{id}/entries"| API
  API -->|"product.visible(access); archived → 409"| Products[(products.json)]
  API -->|"append, then atomic snapshot write"| Stories[(stories.json)]
```

## Behavior

- A story belongs to one product. Listing, reading and appending require the product to be visible to the caller under
  the existing product grant; otherwise the API answers 404, exactly as for a missing story.
- Archived products keep their stories readable and reject new stories and entries with 409.
- Entry kinds: `conversation`, `note`, `question`, `answer`, `decision`, `assumption`, `attachment_ref`. An
  answer must set `replies_to` to a question in the same story; no other kind may set it.
- Entries are never edited or deleted. Each records its author (the signed-in login, or `local`) and time.
- Limits: title 1–200 bytes, entry text 1–20,000 bytes, 1,000 entries per story.
- Client documents (PDF, PNG, JPEG, plain text, Markdown, CSV; up to 5 MiB) are uploaded as `attachment` entries
  (`POST /api/v1/stories/{id}/attachments`, raw body, `X-Zenchron-File-Name`). Bytes are stored under the control-plane
  data directory at a path built from IDs, written through a temporary file and rename, with their SHA-256 recorded.
  Downloads (`GET /api/v1/stories/{id}/attachments/{entry}`) need the same product access, are served as attachments
  with `nosniff`, and are refused if the stored bytes no longer match the digest. `attachment_ref` remains for
  references to documents held elsewhere.
- The tab shows loading, load-failure with Retry, empty-workspace and empty-story states, and the server's message
  when a save is refused.

Not yet implemented: requirement extraction and clarification (#622), linking stories to Objectives (#623).

## Verification

- `go test ./cmd/zenchron -run TestStory -count=1`: append-only entries, answer/question linkage, restart persistence,
  and 404 for a caller outside the product.
- `npm run test:e2e -- e2e/workspace-stories.spec.ts`: against the isolated control plane, creates a story, records a
  conversation, question and linked answer, reloads, and checks no horizontal overflow at 390 px; Mock shows no Stories
  tab and makes no story requests.
