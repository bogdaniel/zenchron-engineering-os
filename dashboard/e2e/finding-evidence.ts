import { expect, type Page } from '@playwright/test';

// recordFindingEvidence records, as the signed-in person, passed finding evidence on the objective's current integrated
// candidate for every review finding of its WorkGraph (#1025), and requires the control plane to accept it.
export async function recordFindingEvidence(page: Page, objectiveID: string) {
  const recorded = await page.evaluate(async (id) => {
    type Graph = { objective_id: string; units: { key: string; kind: string; run_ids: string[]; candidate?: string }[];
      messages: { id: string; type: string; from: string; lineage?: string }[] };
    const graphs: Graph[] = await fetch('/api/v1/work-graphs').then((response) => response.json());
    const graph = graphs.find((item) => item.objective_id === id);
    const integrate = graph?.units.find((unit) => unit.kind === 'integrate');
    if (!graph || !integrate) throw new Error('the objective has no integrate unit');
    const reviewers = graph.units.filter((unit) => unit.kind === 'review').map((unit) => unit.key);
    const findings = graph.messages.filter((message) => message.type === 'finding' && reviewers.includes(message.from))
      .map((message) => message.lineage ?? message.id);
    const response = await fetch(`/api/v1/agent-runs/${integrate.run_ids[integrate.run_ids.length - 1]}/evidence`, {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ kind: 'finding',
        commit_sha: integrate.candidate, result: 'passed', summary: 'E2E: the finding is addressed on this candidate.', findings }) });
    return { status: response.status, body: await response.text() };
  }, objectiveID);
  expect(recorded.status, recorded.body).toBe(201);
}
