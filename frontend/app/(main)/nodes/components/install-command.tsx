'use client';

import { useEffect, useMemo, useState } from 'react';
import { Copy, Eye, EyeOff } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { toast } from 'sonner';

import { Button } from '@/components/ui/button';
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { copyTextToClipboard } from '@/lib/utils';
import type { NodeItem } from '@/lib/services/openflare';

import {
  buildComputeInstallCommand,
  buildEdgeDockerInstallCommand,
  buildEdgeInstallCommand,
  getServerUrl,
} from './node-utils';

export function InstallCommand({ node }: { node: NodeItem }) {
  const t = useTranslations('nodes.install');
  const tn = useTranslations('nodes');
  const [serverUrl, setServerUrl] = useState('');
  const [deploymentVersion, setDeploymentVersion] = useState<
    'stable' | 'development'
  >('stable');
  const [showSecrets, setShowSecrets] = useState(false);
  const isCompute = node.node_type === 'compute_node';

  useEffect(() => {
    if (typeof window !== 'undefined' && !serverUrl) {
      setServerUrl(window.location.origin);
    }
  }, [serverUrl]);

  const normalizedServerUrl = getServerUrl(serverUrl);
  const scriptCommand = useMemo(() => {
    if (!normalizedServerUrl || !node.access_token) {
      return '';
    }
    return isCompute
      ? buildComputeInstallCommand(
          normalizedServerUrl,
          node.access_token,
          deploymentVersion === 'development',
        )
      : buildEdgeInstallCommand(
          normalizedServerUrl,
          node.access_token,
          node.ofc_peer_listen_port,
        );
  }, [
    isCompute,
    normalizedServerUrl,
    node.access_token,
    node.ofc_peer_listen_port,
    deploymentVersion,
  ]);

  const dockerCommand = useMemo(() => {
    if (isCompute || !normalizedServerUrl || !node.access_token) {
      return '';
    }
    return buildEdgeDockerInstallCommand(
      normalizedServerUrl,
      node.access_token,
      deploymentVersion,
      node.ofc_peer_listen_port,
      node.tunnel_ingress_port,
    );
  }, [
    isCompute,
    normalizedServerUrl,
    node.access_token,
    node.ofc_peer_listen_port,
    node.tunnel_ingress_port,
    deploymentVersion,
  ]);

  const handleCopy = async (value: string, message: string) => {
    const ok = await copyTextToClipboard(value);
    if (ok) {
      toast.success(message);
    } else {
      toast.error(t('copyFailed'));
    }
  };

  return (
    <Card className='border-dashed shadow-none'>
      <CardHeader className='flex flex-wrap items-start justify-between gap-4 pb-3'>
        <div className='flex min-w-0 flex-col gap-1'>
          <CardTitle className='text-base font-semibold'>
            {t(isCompute ? 'computeTitle' : 'edgeTitle')}
          </CardTitle>
          <CardDescription>
            {t(isCompute ? 'computeDesc' : 'edgeDesc')}
          </CardDescription>
        </div>
        <div className='flex flex-wrap gap-2'>
          {scriptCommand ? (
            <Button
              variant='secondary'
              size='sm'
              className='h-7 text-xs'
              onClick={() => void handleCopy(scriptCommand, t('copiedScript'))}
            >
              <Copy data-icon='inline-start' />
              {t('copyScript')}
            </Button>
          ) : null}
          {dockerCommand ? (
            <Button
              variant='secondary'
              size='sm'
              className='h-7 text-xs'
              onClick={() => void handleCopy(dockerCommand, t('copiedDocker'))}
            >
              <Copy data-icon='inline-start' />
              {t('copyDocker')}
            </Button>
          ) : null}
        </div>
      </CardHeader>
      <CardContent className='flex flex-col gap-4'>
        <dl className='grid gap-4 border-b border-dashed pb-4 sm:grid-cols-2'>
          <div className='min-w-0'>
            <dt className='flex h-8 items-center text-xs text-muted-foreground'>
              {t('nodeId')}
            </dt>
            <dd className='mt-1 text-sm font-medium wrap-anywhere'>
              {node.node_id}
            </dd>
          </div>
          <div className='min-w-0'>
            <dt className='flex items-center gap-2 text-xs text-muted-foreground'>
              {t(isCompute ? 'computeToken' : 'agentToken')}
              <Button
                type='button'
                variant='ghost'
                size='icon-sm'
                aria-label={showSecrets ? t('hideToken') : t('showToken')}
                title={showSecrets ? t('hideToken') : t('showToken')}
                onClick={() => setShowSecrets((visible) => !visible)}
              >
                {showSecrets ? <EyeOff /> : <Eye />}
              </Button>
            </dt>
            <dd
              className={`mt-1 text-sm font-medium wrap-anywhere transition-[filter] ${showSecrets ? '' : 'blur-sm select-none'}`}
            >
              {node.access_token || tn('na')}
            </dd>
          </div>
        </dl>

        <div className='grid gap-4 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]'>
          <div className='flex min-w-0 flex-col gap-2'>
            <Label htmlFor='node-install-server-url'>{t('serverUrl')}</Label>
            <Input
              id='node-install-server-url'
              value={serverUrl}
              onChange={(event) => setServerUrl(event.target.value)}
              placeholder='https://openflare.example.com'
            />
            <p className='text-xs text-muted-foreground'>
              {t('serverUrlHint')}
            </p>
          </div>
          <div className='flex min-w-0 flex-col gap-2'>
            <Label htmlFor='node-install-version'>
              {t('deploymentVersion')}
            </Label>
            <Select
              value={deploymentVersion}
              onValueChange={(value) =>
                setDeploymentVersion(value as 'stable' | 'development')
              }
            >
              <SelectTrigger id='node-install-version' className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='stable'>{t('stableVersion')}</SelectItem>
                <SelectItem value='development'>
                  {t(isCompute ? 'canaryVersion' : 'developmentVersion')}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>

        {!node.access_token ? (
          <p className='text-sm text-muted-foreground'>{t('noToken')}</p>
        ) : !normalizedServerUrl ? (
          <p className='text-sm text-muted-foreground'>{t('needServerUrl')}</p>
        ) : (
          <>
            {scriptCommand ? (
              <div className='flex min-w-0 flex-col gap-2'>
                <p className='text-sm font-medium'>
                  {t(isCompute ? 'computeScriptLabel' : 'edgeScriptLabel')}
                </p>
                <p className='text-xs text-muted-foreground'>
                  {t(isCompute ? 'computeScriptHint' : 'edgeScriptHint')}
                </p>
                <pre
                  className={`overflow-x-auto rounded-lg border border-dashed bg-muted/20 p-3 text-xs whitespace-pre-wrap transition-[filter] ${showSecrets ? '' : 'blur-sm select-none'}`}
                >
                  {scriptCommand}
                </pre>
              </div>
            ) : null}
            {dockerCommand ? (
              <div className='flex min-w-0 flex-col gap-2'>
                <p className='text-sm font-medium'>{t('dockerLabel')}</p>
                <p className='text-xs text-muted-foreground'>
                  {t('edgeDockerHint')}
                </p>
                <pre
                  className={`overflow-x-auto rounded-lg border border-dashed bg-muted/20 p-3 text-xs whitespace-pre-wrap transition-[filter] ${showSecrets ? '' : 'blur-sm select-none'}`}
                >
                  {dockerCommand}
                </pre>
              </div>
            ) : null}
          </>
        )}
      </CardContent>
    </Card>
  );
}
