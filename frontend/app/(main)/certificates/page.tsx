'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useMemo, useState } from 'react';
import { FileKey, Plus, RefreshCw, Upload } from 'lucide-react';
import { toast } from 'sonner';

import {
  ConfirmDialog,
  ErrorInline,
  LoadingStateWithBorder,
  PageContainer,
  PageHeader,
} from '@/components/common';
import { Button } from '@/components/ui/button';
import type { TlsCertificateItem } from '@/lib/services/openflare';
import { TlsCertificateService } from '@/lib/services/openflare';
import { CertificateConsole } from './certificate-console';

import { CertificateApplyDialog } from '../websites/components/certificate-apply-dialog';
import { CertificateDetailDialog } from '../websites/components/certificate-detail-dialog';
import { CertificateEditorDialog } from '../websites/components/certificate-editor-dialog';
import { CertificateImportDialog } from '../websites/components/certificate-import-dialog';
import { useTranslations } from 'next-intl';

import { getErrorMessage } from '../websites/components/website-utils';

const certificatesQueryKey = ['openflare', 'tls-certificates'];

type CertificateApplyMode = 'edit-acme' | 'convert-upload';

export default function CertificatesPage() {
  const t = useTranslations('certificates');
  const tc = useTranslations('common');
  const queryClient = useQueryClient();
  const [importOpen, setImportOpen] = useState(false);
  const [applyOpen, setApplyOpen] = useState(false);
  const [detailOpen, setDetailOpen] = useState(false);
  const [editorOpen, setEditorOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<TlsCertificateItem | null>(
    null,
  );
  const [selectedCertificateId, setSelectedCertificateId] = useState<
    number | null
  >(null);
  const [applyCertificate, setApplyCertificate] =
    useState<TlsCertificateItem | null>(null);
  const [applyMode, setApplyMode] = useState<CertificateApplyMode>('edit-acme');

  const certificatesQuery = useQuery({
    queryKey: certificatesQueryKey,
    queryFn: () => TlsCertificateService.list(),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: number) => TlsCertificateService.deleteById(id),
    onSuccess: async () => {
      toast.success(t('deleted'));
      setDeleteTarget(null);
      await queryClient.invalidateQueries({ queryKey: certificatesQueryKey });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  const renewMutation = useMutation({
    mutationFn: (id: number) => TlsCertificateService.renew(id),
    onSuccess: async (cert) => {
      toast.success(t('renewSubmitted', { name: cert.name }));
      await queryClient.invalidateQueries({ queryKey: certificatesQueryKey });
    },
    onError: (error) => toast.error(getErrorMessage(error, t('requestFailed'))),
  });

  const certificates = useMemo(
    () => certificatesQuery.data ?? [],
    [certificatesQuery.data],
  );

  const handleOpenEditor = (certificate: TlsCertificateItem) => {
    if (certificate.provider === 'acme') {
      setApplyMode('edit-acme');
      setApplyCertificate(certificate);
      setApplyOpen(true);
    } else {
      setSelectedCertificateId(certificate.id);
      setEditorOpen(true);
    }
  };

  return (
    <PageContainer>
      <PageHeader
        icon={FileKey}
        title={t('title')}
        description={t('desk.description')}
        actions={
          <>
            <Button
              variant='outline'
              size='sm'
              className='shrink-0'
              onClick={() =>
                void queryClient.invalidateQueries({
                  queryKey: certificatesQueryKey,
                })
              }
            >
              <RefreshCw className='size-3.5 mr-1' />
              {t('refresh')}
            </Button>
            <Button
              variant='outline'
              size='sm'
              className='shrink-0'
              onClick={() => setImportOpen(true)}
            >
              <Upload className='size-3.5' /> {t('importCert')}
            </Button>
            <Button
              size='sm'
              className='shrink-0'
              onClick={() => setApplyOpen(true)}
            >
              <Plus className='size-3.5 mr-1' />
              {t('applyTitle')}
            </Button>
          </>
        }
      />

      {certificatesQuery.isPending ? (
        <LoadingStateWithBorder icon={FileKey} description={t('loadingList')} />
      ) : certificatesQuery.isError ? (
        <ErrorInline
          message={getErrorMessage(certificatesQuery.error, t('requestFailed'))}
          onRetry={() => void certificatesQuery.refetch()}
        />
      ) : (
        <CertificateConsole
          asOf={certificatesQuery.dataUpdatedAt}
          certificates={certificates}
          onView={(item) => {
            setSelectedCertificateId(item.id);
            setDetailOpen(true);
          }}
          onEdit={handleOpenEditor}
          onRenew={(item) => renewMutation.mutate(item.id)}
          renewingId={
            renewMutation.isPending ? renewMutation.variables : undefined
          }
          onDelete={setDeleteTarget}
        />
      )}

      <CertificateImportDialog
        open={importOpen}
        onOpenChange={setImportOpen}
        onImported={(certificate) =>
          toast.success(t('imported', { name: certificate.name }))
        }
      />

      <CertificateApplyDialog
        open={applyOpen && !applyCertificate}
        onOpenChange={setApplyOpen}
        onApplied={(certificate) =>
          toast.success(t('applySubmitted', { name: certificate.name }))
        }
      />

      {applyCertificate ? (
        <CertificateApplyDialog
          open={applyOpen}
          onOpenChange={(open) => {
            setApplyOpen(open);
            if (!open) setApplyCertificate(null);
          }}
          mode={applyMode}
          certificate={applyCertificate}
          onApplied={(certificate) => {
            setApplyCertificate(null);
            toast.success(
              applyMode === 'convert-upload'
                ? t('convertSubmitted', { name: certificate.name })
                : t('reapplySubmitted', { name: certificate.name }),
            );
          }}
        />
      ) : null}

      <CertificateDetailDialog
        certificateId={selectedCertificateId}
        open={detailOpen}
        onOpenChange={setDetailOpen}
        onEdit={() => {
          setDetailOpen(false);
          const item = certificates.find((c) => c.id === selectedCertificateId);
          if (item) handleOpenEditor(item);
        }}
        onDelete={() => {
          const item = certificates.find((c) => c.id === selectedCertificateId);
          if (item) {
            setDetailOpen(false);
            setDeleteTarget(item);
          }
        }}
        deleting={deleteMutation.isPending}
      />

      <CertificateEditorDialog
        certificateId={selectedCertificateId}
        open={editorOpen}
        onOpenChange={setEditorOpen}
        onSaved={(certificate) =>
          toast.success(t('updated', { name: certificate.name }))
        }
        onConvert={(certificate) => {
          setEditorOpen(false);
          setApplyMode('convert-upload');
          setApplyCertificate(certificate);
          setApplyOpen(true);
        }}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t('deleteTitle')}
        description={t('deleteDesc', { name: deleteTarget?.name ?? '' })}
        confirmLabel={tc('delete')}
        cancelLabel={tc('cancel')}
        loading={deleteMutation.isPending}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </PageContainer>
  );
}
