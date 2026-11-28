import {useCallback, useEffect, useMemo, useRef, useState} from 'react';
import type {FormEvent} from 'react';
import {Banner} from '@astryxdesign/core/Banner';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {CheckboxInput} from '@astryxdesign/core/CheckboxInput';
import {DateTimeInput} from '@astryxdesign/core/DateTimeInput';
import type {ISODateTimeString} from '@astryxdesign/core/DateTimeInput';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {FormLayout} from '@astryxdesign/core/FormLayout';
import {Heading} from '@astryxdesign/core/Heading';
import {Icon} from '@astryxdesign/core/Icon';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Layout, LayoutContent, LayoutHeader, StackItem, HStack, VStack} from '@astryxdesign/core/Layout';
import {Link} from '@astryxdesign/core/Link';
import {NumberInput} from '@astryxdesign/core/NumberInput';
import {ProgressBar} from '@astryxdesign/core/ProgressBar';
import {Section} from '@astryxdesign/core/Section';
import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {Table, TableBody, TableCell, TableHeader, TableHeaderCell, TableRow} from '@astryxdesign/core/Table';
import {Text} from '@astryxdesign/core/Text';
import {TextArea} from '@astryxdesign/core/TextArea';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Bot, CalendarClock, Send, Sparkles, Trash2} from 'lucide-react';

type WritingMode = 'manual' | 'autonomous';
type DraftKind = 'text' | 'link';
type PostStatus = 'scheduled' | 'posting' | 'posted' | 'failed' | 'cancelled';

type Draft = {
  id: number;
  title: string;
  text: string;
  url: string;
  kind: DraftKind;
};

type QueuePost = {
  id: string;
  subreddit: string;
  title?: string;
  text?: string;
  url?: string;
  scheduledAt: string;
  status: PostStatus;
  redditUrl?: string;
  error?: string;
  attempts: number;
};

type Series = {
  id: string;
  subreddit: string;
  createdAt: string;
  posts: QueuePost[];
};

type Status = {
  configured: boolean;
  account?: string;
  series: Series[];
  agentAvailable: boolean;
  redirectUri: string;
};

type Community = {
  name: string;
  title: string;
  description: string;
  nsfw: boolean;
  rules: Array<{name: string; description: string}>;
};

const statusMeta: Record<PostStatus, {label: string; variant: 'success' | 'warning' | 'error' | 'accent' | 'neutral'}> = {
  scheduled: {label: 'Scheduled', variant: 'accent'},
  posting: {label: 'Publishing now', variant: 'warning'},
  posted: {label: 'Posted', variant: 'success'},
  failed: {label: 'Needs review', variant: 'error'},
  cancelled: {label: 'Cancelled', variant: 'neutral'},
};

let nextDraftID = 1;
function blankDraft(): Draft {
  return {id: nextDraftID++, title: '', text: '', url: '', kind: 'text'};
}

function localDateTime(date = new Date(Date.now() + 10 * 60 * 1000)) {
  const local = new Date(date.getTime() - date.getTimezoneOffset() * 60 * 1000);
  return local.toISOString().slice(0, 16) as ISODateTimeString;
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(path, {
    ...init,
    credentials: 'same-origin',
    headers: init.body ? {'Content-Type': 'application/json'} : undefined,
  });
  const data = await response.json();
  if (!response.ok) {
    throw new Error(data.error || `Request failed with status ${response.status}`);
  }
  return data as T;
}

function formatDate(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : new Intl.DateTimeFormat(undefined, {dateStyle: 'medium', timeStyle: 'short'}).format(date);
}

export default function App() {
  const [status, setStatus] = useState<Status | null>(null);
  const [setup, setSetup] = useState({clientId: '', clientSecret: '', contactUsername: ''});
  const [subreddit, setSubreddit] = useState('');
  const [community, setCommunity] = useState<Community | null>(null);
  const [rulesConfirmed, setRulesConfirmed] = useState(false);
  const [mode, setMode] = useState<WritingMode>('manual');
  const [brief, setBrief] = useState('');
  const [drafts, setDrafts] = useState<Draft[]>([blankDraft()]);
  const [startAt, setStartAt] = useState<ISODateTimeString>(localDateTime());
  const [intervalMinutes, setIntervalMinutes] = useState(0);
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const formRef = useRef<HTMLFormElement>(null);

  const loadStatus = useCallback(async () => {
    try {
      setStatus(await request<Status>('/api/status'));
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Could not load the app');
    }
  }, []);

  useEffect(() => {
    void loadStatus();
    const timer = window.setInterval(() => void loadStatus(), 5000);
    return () => window.clearInterval(timer);
  }, [loadStatus]);

  function updateDraft(id: number, update: Partial<Draft>) {
    setDrafts(current => current.map(draft => draft.id === id ? {...draft, ...update} : draft));
  }

  function changeCount(value: number) {
    const count = Math.max(1, Math.min(25, Math.round(value || 1)));
    setDrafts(current => {
      const next = current.slice(0, count);
      while (next.length < count) next.push(blankDraft());
      return next;
    });
  }

  function removeDraft(id: number) {
    setDrafts(current => current.filter(draft => draft.id !== id));
  }

  async function saveSetup(event: FormEvent) {
    event.preventDefault();
    setBusy('setup');
    setError('');
    try {
      await request('/api/setup', {method: 'POST', body: JSON.stringify(setup)});
      setSetup({clientId: '', clientSecret: '', contactUsername: ''});
      await loadStatus();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Setup failed');
    } finally {
      setBusy('');
    }
  }

  async function loadCommunity() {
    setBusy('community');
    setError('');
    setRulesConfirmed(false);
    try {
      setCommunity(await request<Community>(`/api/subreddits/${encodeURIComponent(subreddit)}`));
    } catch (reason) {
      setCommunity(null);
      setError(reason instanceof Error ? reason.message : 'Could not load the community');
    } finally {
      setBusy('');
    }
  }

  async function generateDrafts() {
    if (drafts.some(draft => draft.title || draft.text || draft.url) && !window.confirm('Replace the current drafts with fresh OpenCode drafts?')) {
      return;
    }
    setBusy('generate');
    setError('');
    setNotice('');
    try {
      const result = await request<{posts: Array<Omit<Draft, 'id' | 'kind'>>}>('/api/drafts/generate', {
        method: 'POST',
        body: JSON.stringify({subreddit, brief, count: drafts.length}),
      });
      setDrafts(result.posts.map(post => ({...post, id: nextDraftID++, kind: 'text'})));
      setNotice('Fresh drafts are ready. Make them yours, then schedule.');
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Draft generation failed');
    } finally {
      setBusy('');
    }
  }

  async function schedule(event: FormEvent) {
    event.preventDefault();
    const parsedStart = new Date(startAt);
    if (Number.isNaN(parsedStart.getTime())) {
      setError('Choose a valid first posting time.');
      return;
    }
    setBusy('schedule');
    setError('');
    setNotice('');
    try {
      const payload: Record<string, unknown> = {
        mode,
        subreddit,
        startAt: parsedStart.toISOString(),
        intervalMinutes,
        rulesConfirmed,
      };
      if (mode === 'autonomous') {
        payload.brief = brief;
        payload.count = drafts.length;
      } else {
        payload.posts = drafts.map(draft => ({
          title: draft.title,
          text: draft.kind === 'text' ? draft.text : '',
          url: draft.kind === 'link' ? draft.url : '',
        }));
      }
      await request<Series>('/api/series', {method: 'POST', body: JSON.stringify(payload)});
      setNotice(mode === 'autonomous' ? 'OpenCode wrote the series and put it on the schedule.' : 'Your series is on the schedule.');
      await loadStatus();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Could not schedule the series');
    } finally {
      setBusy('');
    }
  }

  async function cancelSeries(id: string) {
    if (!window.confirm('Cancel every scheduled post in this series? This cannot be undone.')) return;
    setError('');
    try {
      await request(`/api/series/${id}/cancel`, {method: 'POST', body: '{}'});
      setNotice('The remaining schedule was cancelled.');
      await loadStatus();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Could not cancel the series');
    }
  }

  async function retryPost(id: string) {
    if (!window.confirm('Check your Reddit profile first. Retry only if this post is not already there.')) return;
    setError('');
    try {
      await request(`/api/posts/${id}/retry`, {method: 'POST', body: JSON.stringify({confirmed: true})});
      setNotice('The post is back in the queue.');
      await loadStatus();
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : 'Could not retry the post');
    }
  }

  const queue = useMemo(() => (status?.series ?? []).flatMap(series => series.posts.map(post => ({seriesID: series.id, post}))), [status?.series]);
  const hasDraftContent = drafts.some(draft => draft.title || draft.text || draft.url);

  return (
    <Layout
      height="fill"
      padding={0}
      header={
        <LayoutHeader hasDivider label="Postline header">
          <Section variant="transparent" padding={4}>
            <HStack gap={4} vAlign="center" wrap="wrap">
              <StackItem size="fill">
                <VStack gap={1}>
                  <HStack gap={2} vAlign="center">
                    <Icon icon={Send} size="md" />
                    <Text type="large" weight="bold">Postline</Text>
                  </HStack>
                  <Text type="supporting">Your Reddit, on your rhythm.</Text>
                </VStack>
              </StackItem>
              {status?.account && (
                <HStack gap={2} vAlign="center">
                  <StatusDot variant="success" label="Reddit connected" />
                  <Text type="label">u/{status.account}</Text>
                </HStack>
              )}
            </HStack>
          </Section>
        </LayoutHeader>
      }
      content={
        <LayoutContent padding={4} label="Postline workspace">
          <VStack gap={5} width="100%" maxWidth={1180}>
            {error && <Banner status="error" title="Something needs attention" description={error} />}
            {notice && <Banner status="success" title={notice.startsWith('OpenCode') || notice.startsWith('Your series') ? 'Series scheduled' : 'All set'} description={notice} isDismissable onDismiss={() => setNotice('')} />}
            {!status ? (
              <Section><ProgressBar label="Loading Postline" isIndeterminate /></Section>
            ) : !status.configured ? (
              <Section maxWidth={720}>
                <form onSubmit={saveSetup}>
                  <FormLayout>
                    <VStack gap={2}>
                      <Heading level={1} type="display-3">Connect your Reddit app</Heading>
                      <Text color="secondary">One account. Official OAuth. Your credentials stay on this computer.</Text>
                    </VStack>
                    <Text>
                      Create a <Link href="https://www.reddit.com/prefs/apps" isExternalLink>Reddit web app</Link>, then use this exact callback URL:
                    </Text>
                    <Text type="code" display="block">{status.redirectUri}</Text>
                    <TextInput label="Client ID" value={setup.clientId} onChange={value => setSetup(current => ({...current, clientId: value}))} isRequired />
                    <TextInput label="Client secret" type="password" value={setup.clientSecret} onChange={value => setSetup(current => ({...current, clientSecret: value}))} isRequired autoComplete="off" />
                    <TextInput label="Your Reddit username" description="Reddit requires this as contact information in the API user agent." value={setup.contactUsername} onChange={value => setSetup(current => ({...current, contactUsername: value}))} isRequired autoComplete="off" />
                    <HStack hAlign="end"><Button type="submit" variant="primary" label="Save app & continue" isLoading={busy === 'setup'} /></HStack>
                  </FormLayout>
                </form>
              </Section>
            ) : !status.account ? (
              <Section maxWidth={720}>
                <VStack gap={4}>
                  <Heading level={1} type="display-3">Your app is ready</Heading>
                  <Text color="secondary">Authorize the Reddit account you want Postline to use. You can revoke access from Reddit at any time.</Text>
                  <HStack><Button href="/api/auth/reddit" variant="primary" label="Connect Reddit account" /></HStack>
                </VStack>
              </Section>
            ) : (
              <>
                <VStack gap={2}>
                  <Heading level={1} type="display-3">Make something worth reading.</Heading>
                  <Text type="large" color="secondary">Write it yourself or hand OpenCode the brief. Pick the moment; Postline handles the rest.</Text>
                </VStack>
                {error === '' && new URLSearchParams(window.location.search).get('connected') === '1' && (
                  <Banner status="success" title="Reddit connected" description="Your account is ready for scheduling." />
                )}
                <Section>
                  <form ref={formRef} onSubmit={schedule}>
                    <FormLayout>
                      <VStack gap={1}>
                        <Heading level={2}>Create your next series</Heading>
                        <Text color="secondary">Every post in a series has its own unique draft and place in the schedule.</Text>
                      </VStack>
                      <HStack gap={3} vAlign="end" wrap="wrap">
                        <StackItem size="fill">
                          <TextInput label="Subreddit" description="Community name only, without r/" placeholder="golang" value={subreddit} onChange={value => {setSubreddit(value); setCommunity(null); setRulesConfirmed(false);}} isRequired />
                        </StackItem>
                        <StackItem size="static">
                          <Button label="Load community rules" onClick={loadCommunity} isLoading={busy === 'community'} isDisabled={!subreddit} />
                        </StackItem>
                      </HStack>
                      {community && (
                        <Section variant="muted" padding={3}>
                          <VStack gap={3}>
                            <VStack gap={1}>
                              <Heading level={3}>r/{community.name}</Heading>
                              <Text color="secondary">{community.title}{community.nsfw ? ' · 18+' : ''}</Text>
                            </VStack>
                            {community.rules.length === 0 ? (
                              <Text>No community rules are listed. Reddit’s site-wide rules still apply.</Text>
                            ) : community.rules.map(rule => (
                              <VStack gap={1} key={rule.name}>
                                <Text type="label">{rule.name}</Text>
                                <Text type="supporting">{rule.description}</Text>
                              </VStack>
                            ))}
                            <CheckboxInput label="I reviewed the community rules" description="Confirm these drafts belong here and follow the rules." value={rulesConfirmed} onChange={setRulesConfirmed} isRequired />
                          </VStack>
                        </Section>
                      )}
                      <HStack gap={3} vAlign="center" wrap="wrap">
                        <StackItem size="fill">
                          <SegmentedControl label="Writing mode" value={mode} onChange={value => setMode(value as WritingMode)}>
                            <SegmentedControlItem value="manual" label="Manual" icon={<Icon icon={CalendarClock} size="sm" />} />
                            <SegmentedControlItem value="autonomous" label="Autonomous" icon={<Icon icon={Bot} size="sm" />} />
                          </SegmentedControl>
                        </StackItem>
                        <StackItem size="static">
                          <NumberInput label="Number of posts" value={drafts.length} onChange={changeCount} min={1} max={25} step={1} isIntegerOnly isWheelEnabled={false} />
                        </StackItem>
                      </HStack>
                      {mode === 'autonomous' ? (
                        <>
                          <TextArea label="What should OpenCode write?" description="Give it the topic, audience, tone, and any details it must include." placeholder="Start thoughtful, useful discussions for Go developers…" value={brief} onChange={setBrief} rows={6} maxLength={4000} isRequired />
                          <Banner status="warning" title="Autonomous means ready, set, post" description="OpenCode writes all drafts and schedules them immediately after this action. No review step, same connected account, same rate limits." collapsible={false} />
                        </>
                      ) : (
                        <>
                          <Section variant="muted" padding={3}>
                            <VStack gap={3}>
                              <TextArea label="Writing brief" description="Optional until you use OpenCode. Describe the posts you want." value={brief} onChange={setBrief} rows={3} maxLength={4000} />
                              <HStack gap={3} vAlign="center" wrap="wrap">
                                <StackItem size="fill"><Text type="supporting">OpenCode fills your draft cards. You stay in control of every edit.</Text></StackItem>
                                <Button label="Write with OpenCode" icon={<Icon icon={Sparkles} size="sm" />} onClick={generateDrafts} isLoading={busy === 'generate'} isDisabled={!subreddit || !brief || !status.agentAvailable} />
                              </HStack>
                            </VStack>
                          </Section>
                          {drafts.map((draft, index) => (
                            <Card key={draft.id}>
                              <VStack gap={3}>
                                <HStack gap={3} vAlign="center">
                                  <StackItem size="fill"><Heading level={3}>Post {index + 1}</Heading></StackItem>
                                  {drafts.length > 1 && <IconButton label={`Remove post ${index + 1}`} tooltip={`Remove post ${index + 1}`} variant="ghost" icon={<Icon icon={Trash2} size="sm" />} onClick={() => removeDraft(draft.id)} />}
                                </HStack>
                                <TextInput label={`Post ${index + 1} title`} value={draft.title} onChange={value => updateDraft(draft.id, {title: value})} isRequired />
                                <SegmentedControl label={`Post ${index + 1} type`} value={draft.kind} onChange={value => updateDraft(draft.id, {kind: value as DraftKind})}>
                                  <SegmentedControlItem value="text" label="Text" />
                                  <SegmentedControlItem value="link" label="Link" />
                                </SegmentedControl>
                                {draft.kind === 'text' ? (
                                  <TextArea label={`Post ${index + 1} text`} value={draft.text} onChange={value => updateDraft(draft.id, {text: value})} rows={5} maxLength={40000} />
                                ) : (
                                  <TextInput label={`Post ${index + 1} link`} type="url" placeholder="https://example.com/article" value={draft.url} onChange={value => updateDraft(draft.id, {url: value})} isRequired />
                                )}
                              </VStack>
                            </Card>
                          ))}
                        </>
                      )}
                      <HStack gap={3} wrap="wrap">
                        <StackItem size="fill"><DateTimeInput label="First post time" value={startAt} onChange={value => setStartAt(value ?? localDateTime())} isRequired /></StackItem>
                        <StackItem size="fill"><NumberInput label="Gap between posts" description="Use 0 to schedule them together. Reddit can add a backoff." value={intervalMinutes} onChange={setIntervalMinutes} min={0} max={525600} units="minutes" isIntegerOnly isWheelEnabled={false} /></StackItem>
                      </HStack>
                      <HStack gap={3} vAlign="center" wrap="wrap">
                        <StackItem size="fill"><Text type="supporting">{hasDraftContent && mode === 'manual' ? `${drafts.length} unique ${drafts.length === 1 ? 'draft' : 'drafts'} ready.` : 'Scheduled in your local time. Stored as exact UTC instants.'}</Text></StackItem>
                        <Button type="submit" variant="primary" label={mode === 'autonomous' ? 'Generate & schedule' : `Schedule ${drafts.length} ${drafts.length === 1 ? 'post' : 'posts'}`} icon={<Icon icon={mode === 'autonomous' ? Sparkles : CalendarClock} size="sm" />} isLoading={busy === 'schedule'} isDisabled={!rulesConfirmed || busy !== '' || (mode === 'autonomous' && (!brief || !status.agentAvailable))} />
                      </HStack>
                    </FormLayout>
                  </form>
                </Section>
                <Section variant="transparent" padding={0}>
                  <VStack gap={3}>
                    <VStack gap={1}>
                      <Heading level={2}>Publishing queue</Heading>
                      <Text color="secondary">Live status, Reddit backoffs, and direct links to published posts.</Text>
                    </VStack>
                    {queue.length === 0 ? (
                      <EmptyState icon={<Icon icon={CalendarClock} size="lg" />} title="Your queue is wide open" description="Create a series above and it will show up here." actions={<Button label="Start a series" onClick={() => formRef.current?.scrollIntoView()} />} />
                    ) : (
                      <Table density="balanced" dividers="rows" hasHover textOverflow="wrap" verticalAlign="top">
                        <TableHeader><TableRow><TableHeaderCell>Post</TableHeaderCell><TableHeaderCell>Community</TableHeaderCell><TableHeaderCell>Schedule</TableHeaderCell><TableHeaderCell>Status</TableHeaderCell><TableHeaderCell>Action</TableHeaderCell></TableRow></TableHeader>
                        <TableBody>
                          {queue.map(({seriesID, post}) => {
                            const meta = statusMeta[post.status];
                            return (
                              <TableRow key={post.id}>
                                <TableCell><VStack gap={1}><Text type="label" maxLines={2}>{post.title || (post.status === 'posted' ? 'Published draft' : 'Cancelled draft')}</Text>{post.error && <Text type="supporting" maxLines={3}>{post.error}</Text>}</VStack></TableCell>
                                <TableCell><Text>r/{post.subreddit}</Text></TableCell>
                                <TableCell><Text hasTabularNumbers>{formatDate(post.scheduledAt)}</Text></TableCell>
                                <TableCell><HStack gap={2} vAlign="center"><StatusDot variant={meta.variant} label={meta.label} isPulsing={post.status === 'posting'} /><Text>{meta.label}</Text></HStack></TableCell>
                                <TableCell>
                                  {post.status === 'failed' ? <Button size="sm" label="Check & retry" onClick={() => retryPost(post.id)} /> : post.status === 'scheduled' ? <Button size="sm" variant="ghost" label="Cancel series" onClick={() => cancelSeries(seriesID)} /> : post.status === 'posted' && post.redditUrl ? <Link href={post.redditUrl} isExternalLink>View post</Link> : <Text color="secondary">—</Text>}
                                </TableCell>
                              </TableRow>
                            );
                          })}
                        </TableBody>
                      </Table>
                    )}
                  </VStack>
                </Section>
                <Text type="supporting">Local only · Official Reddit API · No account creation</Text>
              </>
            )}
          </VStack>
        </LayoutContent>
      }
    />
  );
}
