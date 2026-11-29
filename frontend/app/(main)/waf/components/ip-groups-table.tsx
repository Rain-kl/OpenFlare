'use client';

import { Download, Eye, Pencil, Play, Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';

import {
  DataTableFrame,
  ListActionButton,
  ListActions,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import type { WAFIPGroup, WAFIPGroupType } from '@/lib/services/openflare';
import { formatDateTime } from '@/lib/utils';

interface IPGroupsTableProps {
  groups: WAFIPGroup[];
  syncingId: number | null;
  onView: (group: WAFIPGroup) => void;
  onEdit: (group: WAFIPGroup) => void;
  onDelete: (group: WAFIPGroup) => void;
  onSync: (group: WAFIPGroup) => void;
  onTest: (group: WAFIPGroup) => void;
}

export function IPGroupsTable({
  groups,
  syncingId,
  onView,
  onEdit,
  onDelete,
  onSync,
  onTest,
}: IPGroupsTableProps) {
  const t = useTranslations('ipGroups');
  const typeLabel = (type: WAFIPGroupType) => t(`types.${type}`);
  return (
    <DataTableFrame>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>{t('columns.name')}</TableHead>
            <TableHead>{t('columns.type')}</TableHead>
            <TableHead>{t('columns.status')}</TableHead>
            <TableHead>{t('columns.ipCount')}</TableHead>
            <TableHead>{t('columns.refCount')}</TableHead>
            <TableHead>{t('columns.syncStatus')}</TableHead>
            <TableHead>{t('columns.updatedAt')}</TableHead>
            <TableHead className='w-[140px] text-center'>
              {t('columns.actions')}
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {groups.map((group) => (
            <TableRow key={group.id}>
              <TableCell className='font-medium'>{group.name}</TableCell>
              <TableCell>
                <Badge variant='outline'>{typeLabel(group.type)}</Badge>
              </TableCell>
              <TableCell>
                <Badge variant={group.enabled ? 'default' : 'secondary'}>
                  {group.enabled ? t('enabled') : t('disabled')}
                </Badge>
              </TableCell>
              <TableCell>{group.ip_list.length}</TableCell>
              <TableCell>{group.referenced_by_rule_count}</TableCell>
              <TableCell className='max-w-[200px] truncate text-sm text-muted-foreground'>
                {group.last_sync_status
                  ? `${group.last_sync_status}: ${group.last_sync_message}`
                  : t('noSyncRecord')}
              </TableCell>
              <TableCell className='text-sm text-muted-foreground'>
                {group.updated_at ? formatDateTime(group.updated_at) : '—'}
              </TableCell>
              <TableCell className='text-center'>
                <ListActions>
                  <ListActionButton
                    icon={Eye}
                    label={t('actions.view')}
                    onClick={() => onView(group)}
                  />
                  <ListActionButton
                    icon={Pencil}
                    label={t('actions.edit')}
                    onClick={() => onEdit(group)}
                  />
                  {group.type === 'automatic' ? (
                    <ListActionButton
                      icon={Play}
                      label={t('actions.test')}
                      onClick={() => onTest(group)}
                    />
                  ) : null}
                  {group.type === 'subscription' ||
                  group.type === 'automatic' ? (
                    <ListActionButton
                      icon={Download}
                      label={
                        group.type === 'automatic'
                          ? t('actions.runNow')
                          : t('actions.syncNow')
                      }
                      disabled={syncingId === group.id}
                      onClick={() => onSync(group)}
                    />
                  ) : null}
                  <ListActionButton
                    icon={Trash2}
                    label={t('actions.delete')}
                    tone='destructive'
                    onClick={() => onDelete(group)}
                  />
                </ListActions>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </DataTableFrame>
  );
}
