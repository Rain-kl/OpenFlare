'use client';

import { Cpu } from 'lucide-react';
import { useTranslations } from 'next-intl';

import { KeyValueGrid, SectionCard } from '@/components/common';
import { computeInstancesPath } from '@/lib/navigation/openflare-nav';
import type { NodeItem } from '@/lib/services/openflare';

import { NodeDetailShell } from '../../components/node-detail-shell';
import { NodeHostResources } from '../../components/node-host-resources';
import {
  formatBytes,
  formatMetricCount,
  getNodeStatusLabel,
  getNodeStatusTone,
} from '../../components/node-utils';
import { ComputeInstanceSettingsTab } from './compute-instance-settings-tab';

export function ComputeInstanceDetail({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes');
  const compute = useTranslations('compute');
  const capacity = node.compute_capacity;

  return (
    <NodeDetailShell
      icon={Cpu}
      title={node.name}
      typeLabel={compute('standalone')}
      statusBadges={[
        {
          label: getNodeStatusLabel(node.status, t),
          tone: getNodeStatusTone(node.status),
        },
      ]}
      backHref={computeInstancesPath}
      backLabel={compute('backToInstances')}
      panels={{
        overview: (
          <div className='space-y-6'>
            <SectionCard title={compute('executorResources')}>
              <KeyValueGrid
                columns={3}
                items={[
                  {
                    label: compute('cpuMillis'),
                    value: formatMetricCount(capacity?.effective_cpu_millis),
                  },
                  {
                    label: compute('memoryAvailable'),
                    value: formatBytes(capacity?.memory_available_bytes),
                  },
                  {
                    label: compute('freeSlots'),
                    value: capacity
                      ? `${capacity.free_invocation_slots} / ${capacity.invocation_slots}`
                      : '—',
                  },
                ]}
              />
            </SectionCard>
            <NodeHostResources nodeId={node.id} />
          </div>
        ),
        settings: <ComputeInstanceSettingsTab node={node} />,
      }}
    />
  );
}
