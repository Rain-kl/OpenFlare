'use client';

import { useQuery } from '@tanstack/react-query';
import { List, Pencil, Plus, Shield } from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';
import Link from 'next/link';

import {
  EmptyState,
  ErrorInline,
  ListActionButton,
  ListActions,
  LoadingState,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent } from '@/components/ui/card';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  attackCategories,
  attackLevels,
  defaultAttackBlockThreshold,
} from '@/lib/services/openflare/attack-types';
import {
  attackGroupsQueryKey,
  WafService,
} from '@/lib/services/openflare/waf.service';

import { AttackRuleCatalog, ruleCounts } from './attack-rule-catalog';
import { RequestWhitelist } from './request-whitelist';

export default function AttackProtectionPage() {
  const t = useTranslations('attackProtection');
  const format = useFormatter();
  const groups = useQuery({
    queryKey: attackGroupsQueryKey,
    queryFn: () => WafService.listAttackGroups(),
  });

  return (
    <PageContainer className='gap-5'>
      <PageHeader
        icon={Shield}
        title={t('title')}
        actions={
          <>
            <AttackRuleCatalog>
              <Button
                variant='outline'
                data-testid='attack-protection-catalog-trigger'
              >
                <List data-icon='inline-start' />
                {t('catalog.title')}
              </Button>
            </AttackRuleCatalog>
            <Button asChild>
              <Link
                href='/attack-protection/editor'
                data-testid='attack-protection-create-link'
              >
                <Plus data-icon='inline-start' />
                {t('create')}
              </Link>
            </Button>
          </>
        }
      />
      <Card className='py-1'>
        <CardContent className='px-0'>
          {groups.isPending && <LoadingState />}
          {groups.isError && (
            <ErrorInline
              className='p-5'
              message={t('loadFailed')}
              onRetry={() => void groups.refetch()}
            />
          )}
          {groups.isSuccess &&
            (groups.data.length === 0 ? (
              <EmptyState title={t('empty')} description={t('description')} />
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className='pl-5'>{t('name')}</TableHead>
                    <TableHead>{t('blockThreshold')}</TableHead>
                    <TableHead>{t('configuredModules')}</TableHead>
                    <TableHead>{t('updatedAt')}</TableHead>
                    <TableHead className='pr-5 text-center'>
                      {t('whitelist.actions')}
                    </TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {groups.data.map((group) => {
                    const { active, overrides } = ruleCounts(group);
                    const levels = attackCategories
                      .map((category) => group.levels[category])
                      .filter(Boolean);
                    return (
                      <TableRow key={group.id}>
                        <TableCell className='pl-5 font-medium'>
                          {group.name}
                        </TableCell>
                        <TableCell className='tabular-nums'>
                          {format.number(
                            group.block_threshold ??
                              defaultAttackBlockThreshold,
                          )}
                        </TableCell>
                        <TableCell>
                          <div className='flex flex-wrap items-center gap-2'>
                            {attackLevels.slice(1).map((level) => {
                              const count = levels.filter(
                                (value) => value === level,
                              ).length;
                              return (
                                count > 0 && (
                                  <span
                                    key={level}
                                    className='text-muted-foreground'
                                  >
                                    {t(`levels.${level}`)} ·{' '}
                                    {format.number(count)}
                                  </span>
                                )
                              );
                            })}
                            {active === 0 &&
                              (levels.some((level) => level !== 'off')
                                ? t('catalog.enabledRules', { count: 0 })
                                : t('levels.off'))}
                            {overrides > 0 && (
                              <Badge variant='secondary'>
                                {t('catalog.overrideCount', {
                                  count: overrides,
                                })}
                              </Badge>
                            )}
                          </div>
                        </TableCell>
                        <TableCell>
                          {format.dateTime(new Date(group.updated_at), {
                            dateStyle: 'medium',
                            timeStyle: 'short',
                          })}
                        </TableCell>
                        <TableCell className='pr-5 text-center'>
                          <ListActions>
                            <ListActionButton
                              icon={Pencil}
                              label={t('edit')}
                              href={`/attack-protection/editor?id=${group.id}`}
                              data-testid={`attack-group-edit-${group.id}`}
                            />
                          </ListActions>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            ))}
        </CardContent>
      </Card>
      <RequestWhitelist />
    </PageContainer>
  );
}
