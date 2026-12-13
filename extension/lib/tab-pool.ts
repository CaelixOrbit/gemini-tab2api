import type { Browser } from 'wxt/browser';
import type { TabReady } from './protocol';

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
    return this.remove(tabId);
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

  reserveIdle(url: string, requestId: string): PoolTab | undefined {
    const idle = this.all.filter((tab) => this.isIdle(tab) && tab.ready?.pageReady);
    const tab = idle.find((tab) => tab.url === url) ?? idle[0];
    if (tab) tab.lease = requestId;
    return tab;
  }

  async create(url: string, requestId: string, timeout: number): Promise<PoolTab> {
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
      const tab: PoolTab = { id: tabId, windowId, url: '', idleSince: Date.now(), lease: requestId };
      this.tabs.set(tabId, tab);
      await this.navigate(tab, url, timeout);
      if (!tab.port || !tab.ready) throw new Error('The managed Gemini tab disconnected during initialization.');
      this.pendingWindows.delete(windowId);
      return tab;
    } catch (error) {
      if (this.pendingWindows.has(windowId)) {
        try {
          await browser.windows.remove(windowId);
          this.removePendingWindow(windowId);
        } catch {
          // Keep the window counted until the browser reports that it closed.
        }
      }
      throw error;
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

  async evictIdle(): Promise<boolean> {
    const idle = this.all.filter((tab) => this.isIdle(tab)).sort((a, b) => a.idleSince - b.idleSince);
    const tab = idle[0];
    if (!tab) return false;
    tab.closing = true;
    try {
      await browser.windows.remove(tab.windowId).catch(() => browser.tabs.remove(tab.id));
      this.remove(tab.id);
      return true;
    } catch {
      return false;
    } finally {
      tab.closing = false;
    }
  }

  private removePendingWindow(windowId: number): void {
    if (!this.pendingWindows.delete(windowId)) return;
    for (const tab of this.tabs.values()) {
      if (tab.windowId === windowId) this.remove(tab.id);
    }
  }

  private isIdle(tab: PoolTab): boolean {
    return !tab.lease && !tab.closing && !this.pendingWindows.has(tab.windowId);
  }
}
