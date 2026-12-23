// readQueue runs at most `limit` reads at a time and the rest in turn. The
// server answers only a few history reads at once, for every page and
// screen together, and refuses the others (429); a page of many cards would
// otherwise lose the trends of some. A refused read is tried again a little
// later, `tries` times in all.
export function readQueue(limit: number, busy: (e: unknown) => boolean, tries = 4, wait = (ms: number) => new Promise<void>((r) => setTimeout(r, ms))) {
  let running = 0;
  const waiting: (() => void)[] = [];
  const next = () => {
    if (running < limit) waiting.shift()?.();
  };
  const enter = () =>
    new Promise<void>((go) => {
      waiting.push(() => {
        running++;
        go();
      });
      next();
    });
  return async function run<T>(read: () => Promise<T>, gone: () => boolean = () => false): Promise<T> {
    for (let n = 1; ; n++) {
      await enter();
      try {
        return await read();
      } catch (e) {
        if (!busy(e) || n >= tries || gone()) throw e;
      } finally {
        running--;
        next();
      }
      await wait(300 * n);
    }
  };
}
