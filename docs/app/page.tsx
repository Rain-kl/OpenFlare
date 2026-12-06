import type { Metadata } from 'next';
import { LandingPage } from '@/components/landing-page';

export const metadata: Metadata = {
  title: '开源自托管的 CDN 平台 | OpenFlare',
  description:
    'OpenFlare 是一套完全开源的 CDN 平台，它能提供分布式缓存、DNS 调度、边缘 WAF 与内网穿透等能力。',
};

export default function HomePage() {
  return <LandingPage locale="zh" />;
}
