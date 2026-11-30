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
      : buildEdgeInstallCommand(normalizedServerUrl, node.access_token);
  }, [isCompute, normalizedServerUrl, node.access_token, deploymentVersion]);

  const dockerCommand = useMemo(() => {
    if (isCompute || !normalizedServerUrl || !node.access_token) {
      return '';
    }
    return buildEdgeDockerInstallCommand(
      normalizedServerUrl,
      node.access_token,
      deploymentVersion,
    );
  }, [isCompute, normalizedServerUrl, node.access_token, deploymentVersion]);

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
      <CardHeader className='flex-row items-start justify-between space-y-0 gap-4'>
        <div>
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
              <Copy className='size-3.5 mr-1' />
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
              <Copy className='size-3.5 mr-1' />
              {t('copyDocker')}
            </Button>
          ) : null}
        </div>
      </CardHeader>
      <CardContent className='space-y-4'>
        <div className='grid gap-4 md:grid-cols-2'>
          <div className='rounded-lg border px-3 py-3'>
            <p className='text-xs text-muted-foreground'>{t('nodeId')}</p>
            <p className='mt-1 text-sm break-all font-medium'>{node.node_id}</p>
          </div>
          <div className='rounded-lg border px-3 py-3'>
            <div className='flex items-center justify-between gap-2'>
              <p className='text-xs text-muted-foreground'>
                {t(isCompute ? 'computeToken' : 'agentToken')}
              </p>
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
            </div>
            <p
              className={`mt-1 text-sm break-all font-medium transition-[filter] ${showSecrets ? '' : 'blur-sm select-none'}`}
            >
              {node.access_token || tn('na')}
            </p>
          </div>
        </div>

        <div className='space-y-2'>
          <Label htmlFor='node-install-server-url'>{t('serverUrl')}</Label>
          <Input
            id='node-install-server-url'
            value={serverUrl}
            onChange={(event) => setServerUrl(event.target.value)}
            placeholder='https://openflare.example.com'
          />
          <p className='text-xs text-muted-foreground'>{t('serverUrlHint')}</p>
          <div className='flex flex-col gap-2 pt-1'>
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
              <div className='space-y-2'>
                <p className='text-sm font-medium'>
                  {t(isCompute ? 'computeScriptLabel' : 'edgeScriptLabel')}
                </p>
                <p className='text-xs text-muted-foreground'>
                  {t(isCompute ? 'computeScriptHint' : 'edgeScriptHint')}
                </p>
                <pre
                  className={`overflow-x-auto rounded-lg border bg-muted/40 p-3 text-xs whitespace-pre-wrap transition-[filter] ${showSecrets ? '' : 'blur-sm select-none'}`}
                >
                  {scriptCommand}
                </pre>
              </div>
            ) : null}
            {dockerCommand ? (
              <div className='flex flex-col gap-2'>
                <p className='text-sm font-medium'>{t('dockerLabel')}</p>
                <p className='text-xs text-muted-foreground'>
                  {t('edgeDockerHint')}
                </p>
                <pre
                  className={`overflow-x-auto rounded-lg border bg-muted/40 p-3 text-xs whitespace-pre-wrap transition-[filter] ${showSecrets ? '' : 'blur-sm select-none'}`}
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
