// Licensed under the Microsoft Public License; see LICENSE-MS-PL.txt.
#pragma once

// Use from a passive work item or file cleanup, never an I/O queue callback.
// Delivered class requests must finish before monitor departure destroys locks
// used by class-extension processing outside the driver's own callbacks.
class ClassQueuePause {
    WDFQUEUE queue;
    bool restart = false;
public:
    explicit ClassQueuePause(WDFQUEUE value) : queue(value) {
        if (queue) {
            restart = (WdfIoQueueGetState(queue, nullptr, nullptr) & WdfIoQueueDispatchRequests) != 0;
            WdfIoQueueStopSynchronously(queue);
        }
    }
    ~ClassQueuePause() { if (queue && restart) WdfIoQueueStart(queue); }
    ClassQueuePause(const ClassQueuePause &) = delete;
    ClassQueuePause &operator=(const ClassQueuePause &) = delete;
};
