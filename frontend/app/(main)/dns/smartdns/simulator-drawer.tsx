'use client';

import { useMutation, useQuery } from '@tanstack/react-query';
import { Loader2, Play } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useState } from 'react';
import { toast } from 'sonner';

import { Sensitive } from '@/components/common';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet';
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table';
import {
  SmartDNSService,
  smartdnsQueryKey,
  type SmartDNSSimulateInput,
} from '@/lib/services/openflare';
import { copyTextToClipboard, getErrorMessage } from '@/lib/utils';

const clientIPPresets = [
  { ip: '114.114.114.114', labelKey: 'presetCn114' },
  { ip: '223.5.5.5', labelKey: 'presetCnAli' },
  { ip: '8.8.8.8', labelKey: 'presetGlobalGoogle' },
  { ip: '1.1.1.1', labelKey: 'presetCloudflareAsn' },
] as const;

export function SmartDNSSimulatorDrawer({
  open,
  onOpenChange,
  initialPolicyId,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  initialPolicyId?: number;
}) {
  const t = useTranslations('smartdns.simulator');
  const reasons: Record<string, string> = {
    missing_a: t('missingIPv4'),
    missing_aaaa: t('missingIPv6'),
    ipv4_not_listening: t('notListeningIPv4'),
    ipv6_not_listening: t('notListeningIPv6'),
    ipv4_probe_expired: t('probeExpired'),
  };
  const [domain, setDomain] = useState('www.example.com');
  const [qtype, setQType] = useState('both');
  const [at, setAt] = useState('');
  const instances = useTranslations('smartdns.instances');
  const [clientIP, setClientIP] = useState('223.5.5.5');
  const [policyId, setPolicyId] = useState<string>('auto');

  const policiesQuery = useQuery({
    queryKey: [...smartdnsQueryKey, 'policies'],
    queryFn: () => SmartDNSService.listPolicies(),
    enabled: open,
  });

  useEffect(() => {
    if (open) setPolicyId(initialPolicyId ? String(initialPolicyId) : 'auto');
  }, [initialPolicyId, open]);

  const simulateMutation = useMutation({
    mutationFn: (input: SmartDNSSimulateInput) =>
      Promise.all(
        (input.qtype === 'both' ? ['A', 'AAAA'] : [input.qtype]).map((type) =>
          SmartDNSService.simulate({ ...input, qtype: type }),
        ),
      ),
    onError: (error) => toast.error(getErrorMessage(error)),
  });
  const input: SmartDNSSimulateInput = {
    domain: domain.trim(),
    at_unix: at ? Math.floor(new Date(at).getTime() / 1000) : undefined,
    qtype,
    client_ip: clientIP.trim(),
    policy_id: policyId === 'auto' ? undefined : Number(policyId),
  };
  const submitted = simulateMutation.variables;
  const results =
    submitted?.domain === input.domain &&
    submitted?.at_unix === input.at_unix &&
    submitted?.qtype === input.qtype &&
    submitted?.client_ip === input.client_ip &&
    submitted?.policy_id === input.policy_id
      ? simulateMutation.data
      : undefined;
  const canRun =
    !!input.domain && !!input.client_ip && !simulateMutation.isPending;

  return (
    <Sheet
      open={open}
      onOpenChange={(next) => {
        if (!next) simulateMutation.reset();
        onOpenChange(next);
      }}
    >
      <SheetContent className='w-full overflow-y-auto sm:max-w-3xl'>
        <SheetHeader>
          <SheetTitle>{t('title')}</SheetTitle>
          <SheetDescription>{t('description')}</SheetDescription>
        </SheetHeader>

        <div className='space-y-5 px-4 pb-6'>
          <form
            className='grid gap-3 rounded-lg border border-dashed p-4 sm:grid-cols-2'
            onSubmit={(event) => {
              event.preventDefault();
              if (canRun) simulateMutation.mutate(input);
            }}
          >
            <div className='space-y-1.5'>
              <Label htmlFor='sim-domain'>{t('domain')}</Label>
              <Input
                id='sim-domain'
                value={domain}
                placeholder='app.example.com'
                onChange={(e) => setDomain(e.target.value)}
              />
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='sim-client-ip'>{t('clientIp')}</Label>
              <div className='flex gap-2'>
                <Input
                  id='sim-client-ip'
                  data-testid='sim-client-ip'
                  className='min-w-0 flex-1'
                  value={clientIP}
                  placeholder='223.5.5.5'
                  onChange={(e) => setClientIP(e.target.value)}
                />
                <Select
                  value={
                    clientIPPresets.some((preset) => preset.ip === clientIP)
                      ? clientIP
                      : ''
                  }
                  onValueChange={setClientIP}
                >
                  <SelectTrigger
                    data-testid='sim-client-ip-preset'
                    aria-label={t('clientIpPreset')}
                    className='w-36 shrink-0'
                  >
                    <SelectValue placeholder={t('clientIpPreset')} />
                  </SelectTrigger>
                  <SelectContent>
                    {clientIPPresets.map((preset) => (
                      <SelectItem
                        key={preset.ip}
                        value={preset.ip}
                        data-testid={`sim-client-ip-preset-${preset.ip}`}
                      >
                        {preset.ip} · {t(preset.labelKey)}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='sim-qtype'>{t('qtype')}</Label>
              <Select value={qtype} onValueChange={setQType}>
                <SelectTrigger id='sim-qtype' className='w-full'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='both'>A + AAAA</SelectItem>
                  <SelectItem value='CNAME'>CNAME</SelectItem>
                  <SelectItem value='A'>A (IPv4)</SelectItem>
                  <SelectItem value='AAAA'>AAAA (IPv6)</SelectItem>
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='sim-policy'>{t('policy')}</Label>
              <Select value={policyId} onValueChange={setPolicyId}>
                <SelectTrigger id='sim-policy' className='w-full'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value='auto'>{t('policyAuto')}</SelectItem>
                  {(policiesQuery.data ?? []).map((p) => (
                    <SelectItem key={p.id} value={String(p.id)}>
                      {p.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='sim-at'>{t('time')}</Label>
              <Input
                id='sim-at'
                type='datetime-local'
                min='1970-01-02T00:00'
                value={at}
                onChange={(event) => setAt(event.target.value)}
              />
            </div>
            <div className='flex items-end justify-end'>
              <Button
                data-testid='dns-simulate'
                type='submit'
                disabled={!canRun}
              >
                {simulateMutation.isPending ? (
                  <Loader2 data-icon='inline-start' className='animate-spin' />
                ) : (
                  <Play data-icon='inline-start' />
                )}
                {t('run')}
              </Button>
            </div>
          </form>

          {results && (
            <>
              {policiesQuery.data?.some(
                (policy) => policy.id === input.policy_id && !policy.enabled,
              ) && <Badge variant='warning'>{t('preview')}</Badge>}
              <div
                className={
                  results.length > 1
                    ? 'grid gap-3 sm:grid-cols-2'
                    : 'grid gap-3'
                }
              >
                {results.map((result) => {
                  const graph = policiesQuery.data?.find(
                    (p) => p.id === result.selection.policy_id,
                  )?.config?.graph;
                  const path = (result.selection.matched_nodes ?? []).map(
                    (id) => {
                      const node = graph?.nodes.find((item) => item.id === id);
                      const branch = node?.data.cases?.find((item) =>
                        result.selection.matched_conditions?.includes(
                          id + ':' + item.id,
                        ),
                      );
                      return branch?.label || node?.label || id;
                    },
                  );
                  const command =
                    /^[a-z0-9_][a-z0-9._-]*$/i.test(result.domain) &&
                    ['A', 'AAAA', 'CNAME'].includes(result.qtype) &&
                    /^[a-f0-9.:]+$/i.test(result.client.client_ip)
                      ? `dig ${result.domain} ${result.qtype} +subnet=${result.client.client_ip}/${result.client.client_ip.includes(':') ? 128 : 32}`
                      : '';
                  return (
                    <div
                      key={result.qtype}
                      data-testid={`dns-answer-${result.qtype}`}
                      className='min-w-0 space-y-3 rounded-lg border border-dashed p-3'
                    >
                      <div className='flex flex-wrap items-center gap-2'>
                        <Badge variant='outline'>{result.qtype}</Badge>
                        <span className='font-mono text-xs wrap-anywhere'>
                          {result.domain}
                        </span>
                      </div>
                      <div className='grid gap-1.5 text-xs'>
                        <div>
                          <span className='text-muted-foreground'>
                            {t('clientPrefix')}:{' '}
                          </span>
                          <span className='font-mono'>
                            {result.client.client_prefix}
                          </span>
                        </div>
                        <div>
                          <span className='text-muted-foreground'>
                            Geo / ASN:{' '}
                          </span>
                          <span>
                            {result.client.country_iso || '-'}
                            {result.client.region_code
                              ? `-${result.client.region_code}`
                              : ''}{' '}
                            · AS{result.client.asn}{' '}
                            {result.client.asn_name ?? ''}
                          </span>
                        </div>
                        <div>
                          <span className='text-muted-foreground'>
                            {t('matchedPolicy')}:{' '}
                          </span>
                          <span className='font-medium'>
                            {result.selection.policy_name} · TTL{' '}
                            {result.selection.ttl}s
                          </span>
                        </div>
                        <div className='flex flex-wrap gap-1.5'>
                          {result.selection.hysteresis_applied ? (
                            <Badge variant='secondary'>
                              {t('hysteresisBadge')}
                            </Badge>
                          ) : null}
                          {result.selection.fallback_used &&
                          result.selection.answers.length > 0 ? (
                            <Badge variant='destructive'>
                              {t('fallbackBadge')}
                            </Badge>
                          ) : null}
                        </div>
                      </div>

                      <div className='space-y-2'>
                        <h3 className='text-sm font-medium'>
                          {t('selectedAnswers')}
                        </h3>
                        {result.selection.cname_target ? (
                          <p className='font-mono text-sm wrap-anywhere'>
                            CNAME → {result.selection.cname_target}
                          </p>
                        ) : result.selection.answers.length === 0 ? (
                          <p className='text-xs text-muted-foreground'>
                            {result.selection.rcode &&
                              result.selection.rcode + ' · '}
                            {t('noAnswers')}
                          </p>
                        ) : (
                          <div className='flex flex-wrap gap-2'>
                            {result.selection.answers.map((ans) => (
                              <Badge
                                key={`${ans.node_id}-${ans.ip}`}
                                variant='default'
                                className='font-mono'
                              >
                                {ans.name} →{' '}
                                <Sensitive className='tabular-nums'>
                                  {ans.ip}
                                </Sensitive>{' '}
                                ({ans.score.toFixed(3)})
                              </Badge>
                            ))}
                          </div>
                        )}
                      </div>

                      <p className='wrap-anywhere text-xs text-muted-foreground'>
                        {path.join(' → ')}
                      </p>
                      {command && (
                        <Button
                          type='button'
                          size='sm'
                          variant='outline'
                          title={command}
                          onClick={async () => {
                            if (await copyTextToClipboard(command))
                              toast.success(instances('copied'));
                            else toast.error(instances('copyFailed'));
                          }}
                        >
                          {t('copyDig')}
                        </Button>
                      )}
                    </div>
                  );
                })}
              </div>
              {results.map(
                (result) =>
                  result.selection.candidates.length > 0 && (
                    <div key={result.qtype} className='space-y-2'>
                      <h3 className='text-sm font-medium'>
                        {result.qtype} · {t('candidateTrace')}
                      </h3>
                      <Table>
                        <TableHeader>
                          <TableRow>
                            <TableHead>{t('colNode')}</TableHead>
                            <TableHead>{t('colTier')}</TableHead>
                            <TableHead>{t('colRttLoss')}</TableHead>
                            <TableHead>{t('colLoad')}</TableHead>
                            <TableHead>{t('colScore')}</TableHead>
                            <TableHead>{t('colState')}</TableHead>
                          </TableRow>
                        </TableHeader>
                        <TableBody>
                          {result.selection.candidates.map((c) => (
                            <TableRow key={c.node_id}>
                              <TableCell>
                                <div className='font-medium text-xs'>
                                  {c.name}
                                </div>
                                <div className='font-mono text-[11px] text-muted-foreground'>
                                  <Sensitive
                                    className='tabular-nums'
                                    fallback='-'
                                  >
                                    {c.ip}
                                  </Sensitive>
                                </div>
                              </TableCell>
                              <TableCell className='text-xs'>
                                {c.source_tier || '—'}
                              </TableCell>
                              <TableCell className='text-xs tabular-nums'>
                                {c.source_tier
                                  ? `${c.effective_rtt_ms.toFixed(1)} ms / ${(c.loss_rate * 100).toFixed(1)}%`
                                  : '—'}
                              </TableCell>
                              <TableCell className='text-xs tabular-nums'>
                                {c.source_tier
                                  ? `${(c.load_index * 100).toFixed(0)}%`
                                  : '—'}
                              </TableCell>
                              <TableCell className='font-mono text-xs tabular-nums'>
                                {c.source_tier ? c.final_score.toFixed(3) : '—'}
                              </TableCell>
                              <TableCell>
                                {c.selected ? (
                                  <Badge variant='default'>
                                    {t('stateSelected')}
                                  </Badge>
                                ) : c.overloaded ? (
                                  <Badge variant='destructive'>
                                    {t('stateOverloaded')}
                                  </Badge>
                                ) : c.exclusion_reason ? (
                                  <Badge variant='outline'>
                                    {reasons[c.exclusion_reason] ??
                                      c.exclusion_reason}
                                  </Badge>
                                ) : (
                                  <Badge variant='secondary'>
                                    {t('stateCandidate')}
                                  </Badge>
                                )}
                              </TableCell>
                            </TableRow>
                          ))}
                        </TableBody>
                      </Table>
                    </div>
                  ),
              )}
            </>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}
