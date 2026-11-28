import {render, screen, waitFor} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {beforeEach, describe, expect, it, vi} from 'vitest';
import App from './page';

type Status = {
  configured: boolean;
  account?: string;
  agentAvailable: boolean;
  redirectUri: string;
  series: unknown[];
};

const baseStatus: Status = {
  configured: true,
  account: 'testuser',
  agentAvailable: true,
  redirectUri: 'http://127.0.0.1:4142/api/auth/reddit/callback',
  series: [],
};

function jsonResponse(body: unknown, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body,
  } as Response;
}

function mockAPI(status: Status = baseStatus) {
  const calls: Array<{path: string; body?: any}> = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input);
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({path, body});
    if (path === '/api/status') return jsonResponse(status);
    if (path === '/api/setup') {
      status.configured = true;
      return jsonResponse({configured: true});
    }
    if (path === '/api/subreddits/golang') {
      return jsonResponse({name: 'golang', title: 'The Go Programming Language', description: 'Go discussions', nsfw: false, rules: [{name: 'Be constructive', description: 'Keep posts useful'}]});
    }
    if (path === '/api/drafts/generate') {
      return jsonResponse({posts: [{title: 'Agent title', text: 'Agent body', url: ''}]});
    }
    if (path === '/api/series') {
      const series = {id: 'series-1', subreddit: 'golang', createdAt: new Date().toISOString(), posts: []};
      status.series.push(series);
      return jsonResponse(series, 201);
    }
    if (path.endsWith('/cancel')) return jsonResponse({cancelled: true});
    if (path.endsWith('/retry')) return jsonResponse({scheduled: true});
    return jsonResponse({error: 'not found'}, 404);
  }));
  return calls;
}

async function loadRules(user: ReturnType<typeof userEvent.setup>) {
  await user.type(screen.getByLabelText(/Subreddit/), 'golang');
  await user.click(screen.getByRole('button', {name: 'Load community rules'}));
  await screen.findByText('Be constructive');
  await user.click(screen.getByLabelText(/I reviewed the community rules/));
}

describe('Postline', () => {
  beforeEach(() => {
    vi.unstubAllGlobals();
  });

  it('saves Reddit app settings without showing the secret again', async () => {
    const status = {...baseStatus, configured: false, account: undefined};
    const calls = mockAPI(status);
    const user = userEvent.setup();
    render(<App />);

    await screen.findByRole('heading', {name: 'Connect your Reddit app'});
    await user.type(screen.getByLabelText(/Client ID/), 'client-id');
    await user.type(screen.getByLabelText(/Client secret/), 'client-secret');
    await user.type(screen.getByLabelText(/Your Reddit username/), 'testuser');
    await user.click(screen.getByRole('button', {name: 'Save app & continue'}));

    await screen.findByRole('link', {name: 'Connect Reddit account'});
    const setup = calls.find(call => call.path === '/api/setup');
    expect(setup?.body).toEqual({clientId: 'client-id', clientSecret: 'client-secret', contactUsername: 'testuser'});
    expect(screen.queryByDisplayValue('client-secret')).not.toBeInTheDocument();
  });

  it('loads rules and schedules a manual post', async () => {
    const calls = mockAPI();
    const user = userEvent.setup();
    render(<App />);

    await screen.findByRole('heading', {name: 'Create your next series'});
    await loadRules(user);
    await user.type(screen.getByLabelText(/Post 1 title/), 'A useful question');
    await user.type(screen.getByLabelText('Post 1 text'), 'The details behind my question');
    await user.click(screen.getByRole('button', {name: 'Schedule 1 post'}));

    await screen.findByText('Series scheduled');
    const created = calls.find(call => call.path === '/api/series');
    expect(created?.body.mode).toBe('manual');
    expect(created?.body.rulesConfirmed).toBe(true);
    expect(created?.body.intervalMinutes).toBe(0);
    expect(created?.body.posts).toEqual([{title: 'A useful question', text: 'The details behind my question', url: ''}]);
    expect(Number.isNaN(Date.parse(created?.body.startAt))).toBe(false);
  });

  it('lets OpenCode generate editable manual drafts', async () => {
    const calls = mockAPI();
    const user = userEvent.setup();
    render(<App />);

    await screen.findByRole('heading', {name: 'Create your next series'});
    await user.type(screen.getByLabelText(/Subreddit/), 'golang');
    await user.type(screen.getByLabelText('Writing brief'), 'Useful Go discussions');
    await user.click(screen.getByRole('button', {name: 'Write with OpenCode'}));
    await screen.findByDisplayValue('Agent title');
    expect(screen.getByDisplayValue('Agent body')).toBeInTheDocument();
    expect(calls.find(call => call.path === '/api/drafts/generate')?.body.count).toBe(1);
  });

  it('schedules autonomous writing without adding manual drafts', async () => {
    const calls = mockAPI();
    const user = userEvent.setup();
    render(<App />);

    await screen.findByRole('heading', {name: 'Create your next series'});
    await loadRules(user);
    await user.click(screen.getByRole('radio', {name: 'Autonomous'}));
    await user.type(screen.getByLabelText(/What should OpenCode write\?/), 'Useful discussions for Go developers');
    const count = screen.getByLabelText('Number of posts');
    await user.clear(count);
    await user.type(count, '2');
    await user.click(screen.getByRole('button', {name: 'Generate & schedule'}));

    await waitFor(() => {
      const created = calls.find(call => call.path === '/api/series');
      expect(created?.body.mode).toBe('autonomous');
      expect(created?.body.count).toBe(2);
      expect(created?.body.brief).toBe('Useful discussions for Go developers');
      expect(created?.body.posts).toBeUndefined();
    });
  });

  it('removes the exact draft card selected', async () => {
    mockAPI();
    const user = userEvent.setup();
    render(<App />);

    await screen.findByRole('heading', {name: 'Create your next series'});
    const count = screen.getByLabelText('Number of posts');
    await user.clear(count);
    await user.type(count, '2');
    await user.tab();
    await user.type(await screen.findByLabelText(/Post 1 title/), 'First draft');
    await user.type(await screen.findByLabelText(/Post 2 title/), 'Second draft');
    await user.click(screen.getByRole('button', {name: 'Remove post 1'}));

    expect(screen.queryByDisplayValue('First draft')).not.toBeInTheDocument();
    expect(screen.getByDisplayValue('Second draft')).toBeInTheDocument();
  });

  it('shows queue status and requires confirmation before retrying', async () => {
    const status = {...baseStatus, series: [{
      id: 'series-1',
      subreddit: 'golang',
      createdAt: new Date().toISOString(),
      posts: [{id: 'post-1', subreddit: 'golang', title: 'Failed draft', text: 'Body', scheduledAt: new Date().toISOString(), status: 'failed', error: 'Check your account', attempts: 1}],
    }]};
    const calls = mockAPI(status);
    const confirm = vi.fn(() => true);
    vi.stubGlobal('confirm', confirm);
    const user = userEvent.setup();
    render(<App />);

    await screen.findByText('Failed draft');
    await user.click(screen.getByRole('button', {name: 'Check & retry'}));
    expect(confirm).toHaveBeenCalled();
    await waitFor(() => {
      expect(calls.find(call => call.path === '/api/posts/post-1/retry')?.body).toEqual({confirmed: true});
    });
  });
});
