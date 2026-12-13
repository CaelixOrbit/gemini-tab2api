import type { Browser } from 'wxt/browser';
import { isGeminiApp, type FromTab, type TabReady, type ToTab } from './protocol';

type Port = Browser.runtime.Port;

export type PoolTab = {
  id: number;
  windowId: number;
  port?: Port;
  ready?: TabReady;
  url: string;
  idleSince: number;
  lease?: string;
  closing?: boolean;
};

type Navigation = {
  previousPort?: Port;
  url: string;
  resolve: () => void;
  reject: (error: Error) => void;
  timer: ReturnType<typeof setTimeout>;
};

const WORKER_WIDTH = 1280;
const WORKER_HEIGHT = 900;

export class TabPool {
  private readonly tabs = new Map<number, PoolTab>();
  private readonly quarantined = new Map<number, string | undefined>();
  private readonly navigations = new Map<number, Navigation>();
  private readonly pendingWindows = new Set<number>();
  private openingWindows = 0;
  private primary?: number;

  constructor() {
    browser.windows.onRemoved.addListener((windowId) => this.removePendingWindow(windowId));
  }

  get size(): number {
    const otherTabs = this.all.filter((tab) => !this.pendingWindows.has(tab.windowId));
    return otherTabs.length + this.openingWindows + this.pendingWindows.size;
  }

  get all(): PoolTab[] {
    return [...this.tabs.values()].filter(tab => !this.quarantined.has(tab.id));
  }

  quarantine(tab: PoolTab): void {
    this.quarantined.set(tab.id, tab.port?.sender?.documentId);
  }

  closed(tabId: number): PoolTab | undefined {
    this.quarantined.delete(tabId);
    const tab = this.remove(tabId);
    if (this.primary === tabId) this.primary = this.all.find(t => isGeminiApp(t.url))?.id;
    return tab;
  }

  attach(port: Port, tabId: number, windowId: number): PoolTab {
    let tab = this.tabs.get(tabId);
    if (!tab) {
      tab = { id: tabId, windowId, url: '', idleSince: Date.now() };
      this.tabs.set(tabId, tab);
    }
    const retired = this.quarantined.get(tabId);
    if (retired && port.sender?.documentId && retired !== port.sender.documentId) this.quarantined.delete(tabId);
    tab.windowId = windowId;
    tab.port = port;
    tab.ready = undefined;
    tab.url = '';
    return tab;
  }

  disconnect(tab: PoolTab, port: Port): void {
    if (tab.port !== port) return;
    tab.port = undefined;
    tab.ready = undefined;
    if (!this.navigations.has(tab.id)) this.remove(tab.id);
  }

  remove(tabId: number): PoolTab | undefined {
    const tab = this.tabs.get(tabId);
    if (!tab) return;
    this.tabs.delete(tabId);
    tab.port = undefined;
    tab.ready = undefined;
    this.navigations.get(tabId)?.reject(new Error('The Gemini tab closed before it became ready.'));
    return tab;
  }

  update(tab: PoolTab, ready: TabReady): void {
    if (isGeminiApp(ready.url)) this.primary ??= tab.id;
    if (tab.url !== ready.url || !tab.ready?.safeToReuse || !ready.safeToReuse) tab.idleSince = Date.now();
    tab.ready = ready;
    tab.url = ready.url;
    const navigation = this.navigations.get(tab.id);
    if (!navigation || (tab.port === navigation.previousPort && ready.url !== navigation.url)) return;
    if (ready.pageReady || ready.loginRequired || ready.quota?.reached) navigation.resolve();
  }

  release(tab: PoolTab, requestId: string): void {
    if (tab.lease !== requestId) return;
    tab.lease = undefined;
    tab.idleSince = Date.now();
  }

  get idle(): PoolTab[] {
    return this.all.filter(tab => this.isIdle(tab));
  }

  reserveIdle(url: string, requestId: string): PoolTab | undefined {
    const idle = this.idle;
    const tab = idle.find((tab) => tab.url === url) ?? idle[0];
    if (tab) tab.lease = requestId;
    return tab;
  }

  async create(url: string, requestId: string, timeout: number, canNavigate: () => boolean): Promise<PoolTab> {
    this.openingWindows++;
    let windowId: number;
    let tabId: number | undefined;
    try {
      // Reserve the tab before Gemini can connect its content script.
      const opened = await browser.windows.create({
        url: 'about:blank', focused: false, width: WORKER_WIDTH, height: WORKER_HEIGHT,
      });
      if (!opened || opened.id === undefined) throw new Error('The managed Gemini window could not be created.');
      windowId = opened.id;
      tabId = opened.tabs?.[0]?.id;
      this.pendingWindows.add(windowId);
    } finally {
      this.openingWindows--;
    }

    try {
      tabId ??= (await browser.tabs.query({ windowId }))[0]?.id;
      if (tabId === undefined || !this.pendingWindows.has(windowId)) {
        throw new Error('The managed Gemini tab could not be created.');
      }
      const current = await browser.tabs.get(tabId);
      if (current.windowId !== windowId || (current.pendingUrl || current.url) !== 'about:blank' || !canNavigate()) {
        throw new Error('The new tab is no longer available.');
      }
      const tab: PoolTab = { id: tabId, windowId, url: '', idleSince: Date.now(), lease: requestId };
      this.tabs.set(tabId, tab);
      await this.navigate(tab, url, timeout);
      if (!tab.port || !tab.ready) throw new Error('The managed Gemini tab disconnected during initialization.');
      return tab;
    } catch (error) {
      // Login, restriction redirects and replacement documents belong to the
      // user. Only clean up an untouched blank tab we just created.
      if (tabId !== undefined) {
        const tab = this.tabs.get(tabId);
        if (tab) this.release(tab, requestId);
        const current = await browser.tabs.get(tabId).catch(() => undefined);
        if (current?.windowId === windowId && current.url === 'about:blank' && !current.pendingUrl) {
          await browser.tabs.remove(tabId).catch(() => {});
        }
      }
      throw error;
    } finally {
      this.pendingWindows.delete(windowId);
    }
  }

  async navigate(tab: PoolTab, url: string, timeout: number): Promise<void> {
    const ready = new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error('The Gemini page did not become ready in time.')), timeout);
      this.navigations.set(tab.id, { previousPort: tab.port, url, resolve, reject, timer });
    });
    try {
      await Promise.all([ready, browser.tabs.update(tab.id, { url })]);
    } finally {
      const navigation = this.navigations.get(tab.id);
      if (navigation) clearTimeout(navigation.timer);
      this.navigations.delete(tab.id);
      if (!tab.port) this.remove(tab.id);
    }
  }

  // Ask the original content script again immediately before overwriting
  // or closing its page. A replacement document cannot answer on this port.
  async confirmIdle(tab: PoolTab): Promise<boolean> {
    const { port, id, url, idleSince } = tab;
    if (!port || !isGeminiApp(url)) return false;
    const safe = await new Promise<boolean>(resolve => {
      const nonce = crypto.randomUUID();
      const timer = setTimeout(() => finish(false), 1_500);
      function finish(ok: boolean) {
        clearTimeout(timer);
        port!.onMessage.removeListener(reply);
        resolve(ok);
      }
      function reply(message: FromTab) {
        if (message.type === 'tab:idle' && message.nonce === nonce) finish(message.safe && message.url === url);
      }
      port.onMessage.addListener(reply);
      try {
        port.postMessage({ type: 'check_idle', nonce } satisfies ToTab);
      } catch {
        finish(false);
      }
    });
    if (!safe) return false;
    const current = await browser.tabs.get(id).catch(() => undefined);
    return !!current && !current.pendingUrl && current.url === url && !current.pinned &&
      this.tabs.get(id) === tab && tab.port === port && tab.url === url && tab.idleSince === idleSince &&
      !!tab.ready?.safeToReuse && !this.quarantined.has(id);
  }

  async trimIdle(min: number, timeout: number, allowed: () => boolean): Promise<void> {
    const cutoff = Date.now() - timeout;
    const oldest = this.idle.filter(tab => tab.id !== this.primary && tab.idleSince <= cutoff)
      .sort((a, b) => a.idleSince - b.idleSince);
    for (const tab of oldest) {
      if (!allowed() || this.idle.length <= Math.max(1, min)) return;
      if (!this.isIdle(tab) || !await this.confirmIdle(tab)) continue;
      // A real request may have won the lease while the check was in flight.
      if (!allowed() || tab.id === this.primary || !this.isIdle(tab) ||
          tab.idleSince > cutoff || this.idle.length <= Math.max(1, min)) continue;
      tab.closing = true;
      try {
        await browser.tabs.remove(tab.id);
        if (this.tabs.get(tab.id) === tab) this.closed(tab.id);
      } catch {
        tab.closing = false;
      }
    }
  }

  private removePendingWindow(windowId: number): void {
    if (!this.pendingWindows.delete(windowId)) return;
    for (const tab of this.tabs.values()) {
      if (tab.windowId === windowId) this.remove(tab.id);
    }
  }

  private isIdle(tab: PoolTab): boolean {
    return !!tab.port && isGeminiApp(tab.url) && !!tab.ready?.loggedIn && tab.ready.pageReady && tab.ready.safeToReuse &&
      !tab.lease && !tab.closing && !this.pendingWindows.has(tab.windowId) && !this.navigations.has(tab.id);
  }
}
