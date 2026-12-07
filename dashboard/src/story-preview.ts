import type { Story } from './storiesData';
import type { CoverageRow } from './RequirementCoverage';

/** Illustrative Mock fixtures for the Stories tab (#621). Never sent anywhere; Live never shows them. */
const at = '2025-01-08T10:00:00Z';
const story: Story = {
  id: 'STORY-1', product_id: '', title: 'Client kickoff: branded e-commerce', created_by: 'Alex Chen', created_at: at, updated_at: at,
  entries: [
    { id: 'E1', kind: 'conversation', text: 'We need a custom-branded shop with ten payment methods, automated inventory and courier cost calculation.', replies_to: '', affects: [], outcome: '', author: 'Alex Chen', created_at: at },
    { id: 'E2', kind: 'question', text: 'Which payment methods are required at launch?', replies_to: '', affects: [], outcome: '', author: 'Alex Chen', created_at: at },
    { id: 'E3', kind: 'answer', text: 'Cards, PayPal and bank transfer first; the rest in phase two.', replies_to: 'E2', affects: [], outcome: '', author: 'Client', created_at: at },
  ],
  requirements: [
    { id: 'R1', kind: 'functional', sources: ['E1', 'E3'], discovery_run_id: 'RUN-7', effective_revision: 1,
      revisions: [{ revision: 1, statement: 'Accept cards, PayPal and bank transfer at launch', acceptance_criteria: ['Each method completes a test order'], status: 'confirmed', by: 'Alex Chen', at },
        { revision: 2, statement: 'Accept cards, PayPal, bank transfer and Klarna at launch', acceptance_criteria: ['Each method completes a test order'], status: 'conflicting', by: 'agent:Discovery', at }] },
    { id: 'R2', kind: 'functional', sources: ['E1'], discovery_run_id: 'RUN-7', effective_revision: 0,
      revisions: [{ revision: 1, statement: 'Quote courier rates per order', acceptance_criteria: [], status: 'proposed', by: 'agent:Discovery', at }] },
  ],
  discoveries: [{ run_id: 'RUN-7', agent_name: 'Discovery analyst', requested_by: 'Alex Chen', created_at: at, status: 'admitted', problems: [] }],
  proposals: [{ id: 'OBJ-1506', title: 'Checkout payments', description: 'Payment methods for launch.', rationale: '', kind: 'objective',
    requirement_ids: ['R1'], status: 'approved', revision: 2, proposed_by: 'Alex Chen', decided_by: 'Alex Chen', merged_into: '',
    objective_id: 'OBJ-1506', updated_at: at }],
};

export const storyPreview: { stories: Story[]; coverage: CoverageRow[] } = {
  stories: [story],
  coverage: [{ story_id: 'STORY-1', story_title: story.title, requirement_id: 'R1', statement: 'Accept cards, PayPal and bank transfer at launch',
    revision: 1, covered: true, delivered: false, impacted: false,
    items: [{ id: 'OBJ-1506', title: 'Expand test coverage (L1)', kind: 'objective', status: 'on_track', accepted: false,
      acceptance_basis: '', revision: 1, stale: false }], change_requests: [] }],
};
