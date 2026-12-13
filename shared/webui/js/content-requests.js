// Jobs started before reset() belong to an older round: they are aborted and
// must not hand their slot back to the queue that replaced them.
export function createWorkQueue(concurrency = 2) {
  const waiting = [];
  const running = new Set();
  let round = 0;
  let busy = 0;

  async function run(job, controller, startedIn) {
    try {
      await null;
      if (!controller.signal.aborted) await job(controller.signal);
    } catch {
      // A failed job only releases its slot.
    } finally {
      running.delete(controller);
      if (startedIn === round) {
        busy -= 1;
        drain();
      }
    }
  }

  function drain() {
    while (busy < concurrency && waiting.length) {
      const controller = new AbortController();
      running.add(controller);
      busy += 1;
      run(waiting.shift(), controller, round);
    }
  }

  return {
    add(job) {
      waiting.push(job);
      drain();
    },
    reset() {
      round += 1;
      busy = 0;
      waiting.length = 0;
      for (const controller of running) controller.abort();
      running.clear();
    },
    get size() {
      return busy + waiting.length;
    },
  };
}

export function createSelectionRequests() {
  let serial = 0;
  let latest = null;
  return {
    begin() {
      latest?.abort();
      const own = new AbortController();
      const ticket = ++serial;
      latest = own;
      return {signal: own.signal, current: () => ticket === serial && !own.signal.aborted};
    },
    cancel() {
      serial += 1;
      latest?.abort();
      latest = null;
    },
  };
}
