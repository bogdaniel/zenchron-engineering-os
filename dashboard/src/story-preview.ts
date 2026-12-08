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
    { id: '3f9c2a71e0b84d6a9c15f2e8a7b4d903', kind: 'functional', sources: ['E1', 'E3'], discovery_run_id: 'RUN-7', effective_revision: 1,
      revisions: [{ revision: 1, statement: 'Accept cards, PayPal and bank transfer at launch', acceptance_criteria: ['Each method completes a test order'], status: 'confirmed', by: 'Alex Chen', at },
        { revision: 2, statement: 'Accept cards, PayPal, bank transfer and Klarna at launch', acceptance_criteria: ['Each method completes a test order'], status: 'conflicting', by: 'agent:Discovery', at }] },
    { id: '8b21d4c6f9a04e7f8d3c1b2a6e5f7091', kind: 'functional', sources: ['E1'], discovery_run_id: 'RUN-7', effective_revision: 0,
      revisions: [{ revision: 1, statement: 'Quote courier rates per order', acceptance_criteria: [], status: 'proposed', by: 'agent:Discovery', at }] },
  ],
  discoveries: [{ run_id: 'RUN-7', agent_name: 'Discovery analyst', requested_by: 'Alex Chen', created_at: at, status: 'admitted', problems: [] }],
  proposals: [{ id: 'c47e19b2a5d34f8e9b6a0c1d2e3f4a5b', title: 'Checkout payments', description: 'Payment methods for launch.', rationale: '', kind: 'objective',
    requirement_ids: ['3f9c2a71e0b84d6a9c15f2e8a7b4d903'], status: 'approved', revision: 2, proposed_by: 'Alex Chen', decided_by: 'Alex Chen', merged_into: '',
    objective_id: 'c47e19b2a5d34f8e9b6a0c1d2e3f4a5b', created_at: '2025-01-07T15:20:00Z', updated_at: at,
    requirement_revisions: { '3f9c2a71e0b84d6a9c15f2e8a7b4d903': 1 } },
  { id: '5d0e8f3a1b2c4d5e6f708192a3b4c5d6', title: 'Klarna at checkout', description: '', rationale: 'Raised in the kickoff call.',
    kind: 'objective', requirement_ids: ['3f9c2a71e0b84d6a9c15f2e8a7b4d903'], status: 'rejected', revision: 2,
    proposed_by: 'agent:Discovery', decided_by: 'Alex Chen', merged_into: '', objective_id: '',
    created_at: '2025-01-07T15:20:00Z', updated_at: at, requirement_revisions: { '3f9c2a71e0b84d6a9c15f2e8a7b4d903': 1 } },
  { id: '9a7b6c5d4e3f20118273645546372819', title: 'Payment method fallback', description: 'Retry with another method.',
    rationale: '', kind: 'objective', requirement_ids: ['3f9c2a71e0b84d6a9c15f2e8a7b4d903'], status: 'proposed', revision: 1,
    proposed_by: 'Alex Chen', decided_by: '', merged_into: '', objective_id: '', created_at: at, updated_at: at,
    requirement_revisions: { '3f9c2a71e0b84d6a9c15f2e8a7b4d903': 1 } }],
};

export const storyPreview: { stories: Story[]; coverage: CoverageRow[] } = {
  stories: [story],
  coverage: [{ story_id: 'STORY-1', story_title: story.title, requirement_id: '3f9c2a71e0b84d6a9c15f2e8a7b4d903', statement: 'Accept cards, PayPal and bank transfer at launch',
    revision: 1, covered: true, delivered: false, impacted: false,
    items: [{ id: 'c47e19b2a5d34f8e9b6a0c1d2e3f4a5b', title: 'Expand test coverage (L1)', kind: 'objective', status: 'on_track', accepted: false,
      acceptance_basis: '', revision: 1, stale: false }], change_requests: [] }],
};
