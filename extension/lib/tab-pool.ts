import type { Browser } from 'wxt/browser';
import type { TabReady } from './protocol';

type Port = Browser.runtime.Port;

export type PoolTab = {
  id: number;
  windowId: number;
  port: Port;
  ready?: TabReady;
  url: string;
  idleSince: number;
  lease?: string;
};

type ReadyWaiter = {
  resolve: (tab: PoolTab) => void;
  reject: (error: Error) => void;
  timer: ReturnType<typeof setTimeout>;
};

type AttachWaiter = {
  resolve: (tabId: number) => void;
  reject: (error: Error) => void;
  timer: ReturnType<typeof setTimeout>;
};

const WORKER_WIDTH = 1280;
const WORKER_HEIGHT = 900;

function tabClosed(): Error {
  return new Error('The Gemini tab closed before it became ready.');
}

export class TabPool {
  private readonly tabs = new Map<number, PoolTab>();
  private readonly readyWaiters = new Map<number, ReadyWaiter[]>();
  private readonly attachWaiters = new Map<number, AttachWaiter>();

  get size(): number {
    return this.tabs.size;
  }

  get all(): PoolTab[] {
    return [...this.tabs.values()];
  }

  attach(port: Port, tabId: number, windowId: number): PoolTab {
    const tab: PoolTab = { id: tabId, windowId, port, url: '', idleSince: Date.now() };
    this.tabs.set(tabId, tab);
    const waiter = this.attachWaiters.get(windowId);
    if (waiter) {
      this.attachWaiters.delete(windowId);
      clearTimeout(waiter.timer);
      waiter.resolve(tabId);
    }
    return tab;
  }

  detach(tabId: number): void {
    this.tabs.delete(tabId);
    const waiters = this.readyWaiters.get(tabId);
    this.readyWaiters.delete(tabId);
    for (const waiter of waiters ?? []) {
      clearTimeout(waiter.timer);
      waiter.reject(tabClosed());
    }
  }

  update(tab: PoolTab, ready: TabReady): void {
    tab.ready = ready;
    tab.url = ready.url;
    const waiters = this.readyWaiters.get(tab.id);
    if (!waiters) return;
    this.readyWaiters.delete(tab.id);
    for (const waiter of waiters) {
      clearTimeout(waiter.timer);
      waiter.resolve(tab);
    }
  }

  release(tab: PoolTab): void {
    tab.lease = undefined;
    tab.idleSince = Date.now();
  }

  findIdle(url: string): PoolTab | undefined {
    const idle = this.all.filter((tab) => !tab.lease && tab.ready?.loggedIn);
    return idle.find((tab) => tab.url === url) ?? idle[0];
  }

  async create(url: string, timeout: number): Promise<PoolTab> {
    const opened = await browser.windows.create({
      url, focused: false, width: WORKER_WIDTH, height: WORKER_HEIGHT,
    });
    if (!opened) throw new Error('The managed Gemini window could not be created.');
    const windowId = opened.id;
    if (windowId === undefined) throw new Error('The managed Gemini window could not be created.');
    const tabId = opened.tabs?.[0]?.id ?? await this.waitAttach(windowId, timeout);
    const tab = this.tabs.get(tabId);
    if (!tab) throw new Error('The managed Gemini tab could not be attached.');
    if (tab.ready) return tab;
    return this.waitNext(tab, timeout);
  }

  async navigate(tab: PoolTab, url: string, timeout: number): Promise<PoolTab> {
    const next = this.waitNext(tab, timeout);
    await browser.tabs.update(tab.id, { url });
    return next;
  }

  async evictIdle(): Promise<boolean> {
    const idle = this.all.filter((tab) => !tab.lease).sort((a, b) => a.idleSince - b.idleSince);
    const tab = idle[0];
    if (!tab) return false;
    try {
      await browser.windows.remove(tab.windowId);
    } catch {
      try {
        await browser.tabs.remove(tab.id);
      } catch {
        return false;
      }
    }
    this.detach(tab.id);
    return true;
  }

  private waitAttach(windowId: number, timeout: number): Promise<number> {
    return new Promise<number>((resolve, reject) => {
      const waiter: AttachWaiter = {
        resolve, reject,
        timer: setTimeout(() => {
          this.attachWaiters.delete(windowId);
          reject(new Error('The managed Gemini tab did not open in time.'));
        }, timeout),
      };
      this.attachWaiters.set(windowId, waiter);
    });
  }

  private waitNext(tab: PoolTab, timeout: number): Promise<PoolTab> {
    return new Promise<PoolTab>((resolve, reject) => {
      const waiter: ReadyWaiter = {
        resolve, reject,
        timer: setTimeout(() => {
          const list = this.readyWaiters.get(tab.id);
          const index = list?.indexOf(waiter) ?? -1;
          if (list && index >= 0) list.splice(index, 1);
          reject(new Error('The Gemini page did not become ready in time.'));
        }, timeout),
      };
      const list = this.readyWaiters.get(tab.id) ?? [];
      list.push(waiter);
      this.readyWaiters.set(tab.id, list);
    });
  }
}
