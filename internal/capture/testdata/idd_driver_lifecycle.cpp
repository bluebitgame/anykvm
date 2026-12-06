// Execute the production monitor state and callbacks with a framework model
// which invalidates parent locks at departure, as in the retained crash stack.
#include <atomic>
#include <cassert>
#include <cstdint>
#include <cstdio>
#include <memory>
#include <mutex>
#include <condition_variable>
#include <thread>
#include <chrono>
using namespace std;
using NTSTATUS = int32_t;
constexpr NTSTATUS STATUS_SUCCESS = 0;
constexpr NTSTATUS STATUS_GRAPHICS_INDIRECT_DISPLAY_ABANDON_SWAPCHAIN = -1;
#define NT_SUCCESS(s) ((s) >= 0)
#define SUCCEEDED(s) ((s) >= 0)
#define _Use_decl_annotations_
#undef assert
#define assert(test) do { if (!(test)) { fprintf(stderr,"lifecycle check failed at line %d: %s\n",__LINE__,#test); return 1; } } while (0)
struct Queue {mutex lock; condition_variable changed; bool dispatch = true; int active = 0;};
using WDFQUEUE = Queue *;
constexpr unsigned WdfIoQueueDispatchRequests = 2;
static unsigned WdfIoQueueGetState(Queue *q, void *, void *) {
    lock_guard<mutex> held(q->lock);
    return q->dispatch ? WdfIoQueueDispatchRequests : 0;
}
static void WdfIoQueueStopSynchronously(Queue *q) {
    unique_lock<mutex> held(q->lock);
    q->dispatch = false;
    q->changed.wait(held, [&] {return q->active == 0;});
}
static void WdfIoQueueStart(Queue *q) {
    lock_guard<mutex> held(q->lock);
    q->dispatch = true;
}
#include "ClassQueuePause.h"
struct ANYKVM_DISPLAY_MODE {int width = 0, height = 0;};
struct ANYKVM_DISPLAY_TARGET {int id = 0;};
struct FrameStatistics {};
namespace Wrappers {struct Event {};}
struct MonitorState;
struct Monitor {MonitorState *state = nullptr; bool alive = true;};
using IDDCX_MONITOR = Monitor *;
using IDDCX_SWAPCHAIN = void *;
struct IDARG_IN_SETSWAPCHAIN {int RenderAdapterLuid = 0; void *hSwapChain = nullptr, *hNextSurfaceAvailable = nullptr;};
static Monitor *active;
static int releases = 0, invalidReleases = 0, callbackDeletes = 0;
static bool failDevice = false;
struct Direct3DDevice {explicit Direct3DDevice(int) {} int Init() {return failDevice ? -1 : 0;}};
struct SwapChainProcessor {
    Monitor *owner;
    SwapChainProcessor(void *,shared_ptr<Direct3DDevice>,void *,shared_ptr<FrameStatistics>) : owner(active) {}
    ~SwapChainProcessor() {++releases; if (!owner->alive) ++invalidReleases;}
    bool Started() const {return true;}
};
struct DeviceState {
    Monitor *monitor = nullptr;
    ANYKVM_DISPLAY_MODE mode{};
    ANYKVM_DISPLAY_TARGET target{};
    NTSTATUS Remove();
};
static Monitor *WdfObjectGet_MonitorContext(Monitor *m) {return m;}
static NTSTATUS IddCxMonitorDeparture(Monitor *m);
static void WdfObjectDelete(void *) {++callbackDeletes;}
#include "idd_driver_lifecycle.hpp"
static NTSTATUS IddCxMonitorDeparture(Monitor *m) {
    m->alive = false;
    delete m->state;
    m->state = nullptr;
    return STATUS_SUCCESS;
}
int main() {
    Queue queue;
    atomic<bool> parentAlive{true}, classFinished{false}, invalidParentUse{false};
    thread classRequest([&] {
        {lock_guard<mutex> held(queue.lock); ++queue.active; queue.changed.notify_all();}
        // Simulate class-extension work after the driver's callback returned.
        this_thread::sleep_for(chrono::milliseconds(20));
        invalidParentUse = !parentAlive.load();
        classFinished = true;
        {lock_guard<mutex> held(queue.lock); --queue.active; queue.changed.notify_all();}
    });
    {unique_lock<mutex> held(queue.lock); queue.changed.wait(held, [&] {return queue.active != 0;});}
    bool finishedBeforeDeparture, paused;
    {
        ClassQueuePause barrier(&queue);
        finishedBeforeDeparture = classFinished.load();
        paused = !queue.dispatch;
        parentAlive = false;
    }
    classRequest.join();
    assert(finishedBeforeDeparture && paused && queue.dispatch && !invalidParentUse);
    queue.dispatch = false;
    {ClassQueuePause alreadyStopped(&queue);}
    assert(!queue.dispatch);

    Monitor first;
    first.state = new MonitorState({1440,900});
    active = &first;
    IDARG_IN_SETSWAPCHAIN input{};
    assert(MonitorAssignSwapChain(&first,&input) == STATUS_SUCCESS);
    DeviceState device{&first};
    assert(device.Remove() == STATUS_SUCCESS);
    assert(!device.monitor && releases == 1 && invalidReleases == 0);
    assert(device.Remove() == STATUS_SUCCESS && releases == 1);

    Monitor closing;
    closing.state = new MonitorState({1440,900});
    active = &closing;
    closing.state->Retire();
    assert(MonitorAssignSwapChain(&closing,&input) == STATUS_GRAPHICS_INDIRECT_DISPLAY_ABANDON_SWAPCHAIN);
    assert(callbackDeletes == 0 && !closing.state->worker);
    assert(MonitorUnassignSwapChain(&closing) == STATUS_SUCCESS);
    DeviceState second{&closing};
    assert(second.Remove() == STATUS_SUCCESS && invalidReleases == 0);

    Monitor failed;
    failed.state = new MonitorState({1440,900});
    active = &failed;
    failDevice = true;
    assert(MonitorAssignSwapChain(&failed,&input) == STATUS_GRAPHICS_INDIRECT_DISPLAY_ABANDON_SWAPCHAIN);
    assert(callbackDeletes == 0 && !failed.state->worker);
    DeviceState third{&failed};
    assert(third.Remove() == STATUS_SUCCESS && releases == 1);
}
