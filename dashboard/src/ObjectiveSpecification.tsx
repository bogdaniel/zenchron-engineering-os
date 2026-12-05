import { useState } from 'react';
import { Modal, Text } from '@mantine/core';
import { ReadOnlyRunRequest } from './ReadOnlyRunRequest';
import type { Objective } from './objectivesView';

/** Live dialog that queues an agent run writing the Objective's approved specification to its repository (#628). */
export function ObjectiveSpecification({ item, opened, onClose }: { item: Objective; opened: boolean; onClose: () => void }) {
  const [queued, setQueued] = useState('');
  return <Modal opened={opened} onClose={onClose} title={`Specification for ${item.title}`} centered size="lg"
    classNames={{ body: 'objective-decomposition' }}>
    <p className="objective-decomposition-note">An agent writes docs/specs/{item.id}.md with the title, description and
      the confirmed requirements at their approved revisions. Conversations and attachments are never included. The
      change goes through the usual review; a person publishes its pull request.</p>
    <ReadOnlyRunRequest productID={item.product_id} running={false} label="Write specification" agentLabel="Writing agent"
      scope="specification" onStart={async (input) => {
        const response = await fetch(`/api/v1/objectives/${encodeURIComponent(item.id)}/specification`, { method: 'POST',
          headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input) });
        if (!response.ok) throw new Error((await response.text()).trim() || `Request failed (${response.status})`);
        const result = await response.json() as { run_id: string };
        setQueued(result.run_id);
      }} />
    {queued && <Text role="status" size="xs">Queued run {queued.slice(0, 8)}. Follow it in Agents and publish its pull request
      from Reviews.</Text>}
  </Modal>;
}
