// Copyright (c) Microsoft Corporation. Portions adapted from Windows-driver-samples.
// Licensed under the Microsoft Public License; see LICENSE-MS-PL.txt.
#include "Driver.h"
#include "ClassQueuePause.h"

using namespace AnyKVM;
using namespace Microsoft::WRL;
using namespace std;

struct MonitorState {
    shared_ptr<FrameStatistics> stats;
    ANYKVM_DISPLAY_MODE mode;
    mutex processing;
    bool retiring = false;
    unique_ptr<SwapChainProcessor> worker;
    Wrappers::Event cursorEvent;
    explicit MonitorState(ANYKVM_DISPLAY_MODE value) : mode(value) {}
    void Retire() {
        lock_guard<mutex> lock(processing);
        retiring = true;
        worker.reset();
    }
    ~MonitorState() { Retire(); }
};

struct DeviceState {
    shared_ptr<FrameStatistics> stats = make_shared<FrameStatistics>();
    WDFDEVICE device;
    IDDCX_ADAPTER adapter = nullptr;
    IDDCX_MONITOR monitor = nullptr;
    WDFFILEOBJECT owner = nullptr;
    atomic<bool> ready{false};
    atomic<WDFQUEUE> classQueue{nullptr};
    WDFQUEUE controlQueue = nullptr;
    WDFWORKITEM controlWork = nullptr;
    mutex control;
    ANYKVM_DISPLAY_MODE mode{};
    ANYKVM_DISPLAY_TARGET target{};
    explicit DeviceState(WDFDEVICE value) : device(value) {}
    NTSTATUS Initialize();
    NTSTATUS Remove(); // Caller holds control.
    NTSTATUS Configure(WDFFILEOBJECT file, ANYKVM_DISPLAY_MODE requested, ANYKVM_DISPLAY_TARGET *result);
};

struct DeviceContext { DeviceState *state; };
struct MonitorContext { MonitorState *state; };
struct FileContext { bool closing; };
WDF_DECLARE_CONTEXT_TYPE(DeviceContext);
WDF_DECLARE_CONTEXT_TYPE(MonitorContext);
WDF_DECLARE_CONTEXT_TYPE(FileContext);

extern "C" DRIVER_INITIALIZE DriverEntry;
EVT_WDF_DRIVER_DEVICE_ADD DeviceAdd;
EVT_WDF_DEVICE_D0_ENTRY DeviceD0Entry;
EVT_WDF_FILE_CLEANUP FileCleanup;
EVT_IDD_CX_DEVICE_IO_CONTROL DeviceIoControl;
EVT_WDF_WORKITEM ControlWork;
EVT_IDD_CX_ADAPTER_INIT_FINISHED AdapterInitFinished;
EVT_IDD_CX_ADAPTER_COMMIT_MODES AdapterCommitModes;
EVT_IDD_CX_PARSE_MONITOR_DESCRIPTION ParseMonitorDescription;
EVT_IDD_CX_MONITOR_GET_DEFAULT_DESCRIPTION_MODES MonitorDefaultModes;
EVT_IDD_CX_MONITOR_QUERY_TARGET_MODES MonitorTargetModes;
EVT_IDD_CX_MONITOR_ASSIGN_SWAPCHAIN MonitorAssignSwapChain;
EVT_IDD_CX_MONITOR_UNASSIGN_SWAPCHAIN MonitorUnassignSwapChain;

static inline void FillSignalInfo(DISPLAYCONFIG_VIDEO_SIGNAL_INFO& Mode, DWORD Width, DWORD Height, DWORD VSync, bool bMonitorMode)
{
    Mode.totalSize.cx = Mode.activeSize.cx = Width;
    Mode.totalSize.cy = Mode.activeSize.cy = Height;

    // See https://docs.microsoft.com/en-us/windows/win32/api/wingdi/ns-wingdi-displayconfig_video_signal_info
    Mode.AdditionalSignalInfo.vSyncFreqDivider = bMonitorMode ? 0 : 1;
    Mode.AdditionalSignalInfo.videoStandard = 255;

    Mode.vSyncFreq.Numerator = VSync;
    Mode.vSyncFreq.Denominator = 1;
    Mode.hSyncFreq.Numerator = VSync * Height;
    Mode.hSyncFreq.Denominator = 1;

    Mode.scanLineOrdering = DISPLAYCONFIG_SCANLINE_ORDERING_PROGRESSIVE;

    Mode.pixelRate = ((UINT64) VSync) * ((UINT64) Width) * ((UINT64) Height);
}

static IDDCX_MONITOR_MODE CreateIddCxMonitorMode(DWORD Width, DWORD Height, DWORD VSync, IDDCX_MONITOR_MODE_ORIGIN Origin = IDDCX_MONITOR_MODE_ORIGIN_DRIVER)
{
    IDDCX_MONITOR_MODE Mode = {};

    Mode.Size = sizeof(Mode);
    Mode.Origin = Origin;
    FillSignalInfo(Mode.MonitorVideoSignalInfo, Width, Height, VSync, true);

    return Mode;
}

static IDDCX_TARGET_MODE CreateIddCxTargetMode(DWORD Width, DWORD Height, DWORD VSync)
{
    IDDCX_TARGET_MODE Mode = {};

    Mode.Size = sizeof(Mode);
    FillSignalInfo(Mode.TargetVideoSignalInfo.targetVideoSignalInfo, Width, Height, VSync, false);

    return Mode;
}


Direct3DDevice::Direct3DDevice(LUID AdapterLuid) : AdapterLuid(AdapterLuid)
{

}

Direct3DDevice::Direct3DDevice()
{
    AdapterLuid = LUID{};
}

HRESULT Direct3DDevice::Init()
{
    // The DXGI factory could be cached, but if a new render adapter appears on the system, a new factory needs to be
    // created. If caching is desired, check DxgiFactory->IsCurrent() each time and recreate the factory if !IsCurrent.
    HRESULT hr = CreateDXGIFactory2(0, IID_PPV_ARGS(&DxgiFactory));
    if (FAILED(hr))
    {
        return hr;
    }

    // Find the specified render adapter
    hr = DxgiFactory->EnumAdapterByLuid(AdapterLuid, IID_PPV_ARGS(&Adapter));
    if (FAILED(hr))
    {
        return hr;
    }

    // Create a D3D device using the render adapter. BGRA support is required by the WHQL test suite.
    hr = D3D11CreateDevice(Adapter.Get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr, D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0, D3D11_SDK_VERSION, &Device, nullptr, &DeviceContext);
    if (FAILED(hr))
    {
        // If creating the D3D device failed, it's possible the render GPU was lost (e.g. detachable GPU) or else the
        // system is in a transient state.
        return hr;
    }

    return S_OK;
}

#pragma endregion

#pragma region SwapChainProcessor

SwapChainProcessor::SwapChainProcessor(IDDCX_SWAPCHAIN hSwapChain, shared_ptr<Direct3DDevice> Device, HANDLE NewFrameEvent, shared_ptr<FrameStatistics> Stats)
    : m_hSwapChain(hSwapChain), m_Stats(Stats), m_Device(Device), m_hAvailableBufferEvent(NewFrameEvent)
{
    DXGI_ADAPTER_DESC1 desc{};
    if (SUCCEEDED(m_Device->Adapter->GetDesc1(&desc))) {
        m_Stats->vendor = desc.VendorId;
        m_Stats->device = desc.DeviceId;
        m_Stats->software = (desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0;
        m_Stats->renderLuid = (UINT64(UINT32(desc.AdapterLuid.HighPart)) << 32) | desc.AdapterLuid.LowPart;
    }
    m_hTerminateEvent.Attach(CreateEvent(nullptr, FALSE, FALSE, nullptr));

    // Immediately create and run the swap-chain processing thread, passing 'this' as the thread parameter
    if (m_hTerminateEvent.Get())
        m_hThread.Attach(CreateThread(nullptr, 0, RunThread, this, 0, nullptr));
}

SwapChainProcessor::~SwapChainProcessor()
{
    // Alert the swap-chain processing thread to terminate
    SetEvent(m_hTerminateEvent.Get());

    if (m_hThread.Get())
    {
        // Wait for the thread to terminate
        WaitForSingleObject(m_hThread.Get(), INFINITE);
    }
}

DWORD CALLBACK SwapChainProcessor::RunThread(LPVOID Argument)
{
    reinterpret_cast<SwapChainProcessor*>(Argument)->Run();
    return 0;
}

void SwapChainProcessor::Run()
{
    // For improved performance, make use of the Multimedia Class Scheduler Service, which will intelligently
    // prioritize this thread for improved throughput in high CPU-load scenarios.
    DWORD AvTask = 0;
    HANDLE AvTaskHandle = AvSetMmThreadCharacteristicsW(L"Distribution", &AvTask);

    RunCore();

    // Always delete the swap-chain object when swap-chain processing loop terminates in order to kick the system to
    // provide a new swap-chain if necessary.
    WdfObjectDelete((WDFOBJECT)m_hSwapChain);
    m_hSwapChain = nullptr;

    AvRevertMmThreadCharacteristics(AvTaskHandle);
}

void SwapChainProcessor::RunCore()
{
    // Get the DXGI device interface
    ComPtr<IDXGIDevice> DxgiDevice;
    HRESULT hr = m_Device->Device.As(&DxgiDevice);
    if (FAILED(hr))
    {
        return;
    }

    IDARG_IN_SWAPCHAINSETDEVICE SetDevice = {};
    SetDevice.pDevice = DxgiDevice.Get();

    hr = IddCxSwapChainSetDevice(m_hSwapChain, &SetDevice);
    if (FAILED(hr))
    {
        return;
    }

    LARGE_INTEGER previous{};
    auto updateMax = [](atomic<UINT64> &target, UINT64 value) {
        auto old = target.load();
        while (value > old && !target.compare_exchange_weak(old, value)) {}
    };
    // Acquire and release buffers in a loop
    for (;;)
    {
        if (WaitForSingleObject(m_hTerminateEvent.Get(), 0) == WAIT_OBJECT_0) break;
        ComPtr<IDXGIResource> AcquiredBuffer;

        // Ask for the next buffer from the producer
        IDARG_OUT_RELEASEANDACQUIREBUFFER Buffer = {};
        LARGE_INTEGER started{}, acquired{};
        QueryPerformanceCounter(&started);
        hr = IddCxSwapChainReleaseAndAcquireBuffer(m_hSwapChain, &Buffer);
        QueryPerformanceCounter(&acquired);

        // AcquireBuffer immediately returns STATUS_PENDING if no buffer is yet available
        if (hr == E_PENDING)
        {
            ++m_Stats->pending;
            // We must wait for a new buffer
            HANDLE WaitHandles [] =
            {
                m_hAvailableBufferEvent,
                m_hTerminateEvent.Get()
            };
            DWORD WaitResult = WaitForMultipleObjects(ARRAYSIZE(WaitHandles), WaitHandles, FALSE, 16);
            if (WaitResult == WAIT_OBJECT_0 || WaitResult == WAIT_TIMEOUT)
            {
                // We have a new buffer, so try the AcquireBuffer again
                continue;
            }
            else if (WaitResult == WAIT_OBJECT_0 + 1)
            {
                // We need to terminate
                break;
            }
            else
            {
                // The wait was cancelled or something unexpected happened
                hr = HRESULT_FROM_WIN32(WaitResult);
                break;
            }
        }
        else if (SUCCEEDED(hr))
        {
            // We have new frame to process, the surface has a reference on it that the driver has to release
            AcquiredBuffer.Attach(Buffer.MetaData.pSurface);
            ++m_Stats->frames;
            m_Stats->acquireTicks += acquired.QuadPart - started.QuadPart;
            if (previous.QuadPart) {
                UINT64 interval = acquired.QuadPart - previous.QuadPart;
                m_Stats->intervalTicks += interval;
                updateMax(m_Stats->intervalMax, interval);
            }
            previous = acquired;
            if (Buffer.MetaData.PresentDisplayQPCTime && UINT64(acquired.QuadPart) > Buffer.MetaData.PresentDisplayQPCTime) {
                UINT64 late = UINT64(acquired.QuadPart) - Buffer.MetaData.PresentDisplayQPCTime;
                m_Stats->lateTicks += late;
                updateMax(m_Stats->lateMax, late);
            }

            // We have finished processing this frame hence we release the reference on it.
            // If the driver forgets to release the reference to the surface, it will be leaked which results in the
            // surfaces being left around after swapchain is destroyed.
            // NOTE: Although in this sample we release reference to the surface here; the driver still
            // owns the Buffer.MetaData.pSurface surface until IddCxSwapChainReleaseAndAcquireBuffer returns
            // S_OK and gives us a new frame, a driver may want to use the surface in future to re-encode the desktop
            // for better quality if there is no new frame for a while
            AcquiredBuffer.Reset();

            // Indicate to OS that we have finished inital processing of the frame, it is a hint that
            // OS could start preparing another frame
            hr = IddCxSwapChainFinishedProcessingFrame(m_hSwapChain);
            LARGE_INTEGER finished{};
            QueryPerformanceCounter(&finished);
            m_Stats->finishTicks += finished.QuadPart - acquired.QuadPart;
            if (FAILED(hr))
            {
                break;
            }
        }
        else
        {
            // The swap-chain was likely abandoned (e.g. DXGI_ERROR_ACCESS_LOST), so exit the processing loop
            break;
        }
    }
}

#pragma endregion

extern "C" BOOL WINAPI DllMain(HINSTANCE, DWORD, LPVOID) { return TRUE; }

_Use_decl_annotations_
extern "C" NTSTATUS DriverEntry(PDRIVER_OBJECT object, PUNICODE_STRING path) {
    WDF_DRIVER_CONFIG config;
    WDF_DRIVER_CONFIG_INIT(&config, DeviceAdd);
    return WdfDriverCreate(object, path, WDF_NO_OBJECT_ATTRIBUTES, &config, WDF_NO_HANDLE);
}

_Use_decl_annotations_
NTSTATUS DeviceAdd(WDFDRIVER, PWDFDEVICE_INIT init) {
    WDF_PNPPOWER_EVENT_CALLBACKS power;
    WDF_PNPPOWER_EVENT_CALLBACKS_INIT(&power);
    power.EvtDeviceD0Entry = DeviceD0Entry;
    WdfDeviceInitSetPnpPowerEventCallbacks(init, &power);
    WDF_FILEOBJECT_CONFIG files;
    WDF_FILEOBJECT_CONFIG_INIT(&files, WDF_NO_EVENT_CALLBACK, WDF_NO_EVENT_CALLBACK, FileCleanup);
    WDF_OBJECT_ATTRIBUTES fileAttr;
    WDF_OBJECT_ATTRIBUTES_INIT_CONTEXT_TYPE(&fileAttr, FileContext);
    WdfDeviceInitSetFileObjectConfig(init, &files, &fileAttr);

    IDD_CX_CLIENT_CONFIG config;
    IDD_CX_CLIENT_CONFIG_INIT(&config);
    config.EvtIddCxDeviceIoControl = DeviceIoControl;
    config.EvtIddCxAdapterInitFinished = AdapterInitFinished;
    config.EvtIddCxAdapterCommitModes = AdapterCommitModes;
    config.EvtIddCxParseMonitorDescription = ParseMonitorDescription;
    config.EvtIddCxMonitorGetDefaultDescriptionModes = MonitorDefaultModes;
    config.EvtIddCxMonitorQueryTargetModes = MonitorTargetModes;
    config.EvtIddCxMonitorAssignSwapChain = MonitorAssignSwapChain;
    config.EvtIddCxMonitorUnassignSwapChain = MonitorUnassignSwapChain;
    NTSTATUS status = IddCxDeviceInitConfig(init, &config);
    if (!NT_SUCCESS(status)) return status;

    WDF_OBJECT_ATTRIBUTES attr;
    WDF_OBJECT_ATTRIBUTES_INIT_CONTEXT_TYPE(&attr, DeviceContext);
    attr.ExecutionLevel = WdfExecutionLevelPassive;
    // Class-extension file callbacks require an unsynchronized device.
    attr.SynchronizationScope = WdfSynchronizationScopeNone;
    attr.EvtCleanupCallback = [](WDFOBJECT object) {
        delete WdfObjectGet_DeviceContext(object)->state;
    };
    WDFDEVICE device;
    status = WdfDeviceCreate(&init, &attr, &device);
    if (!NT_SUCCESS(status)) return status;
    auto state = new (nothrow) DeviceState(device);
    if (!state) return STATUS_INSUFFICIENT_RESOURCES;
    WdfObjectGet_DeviceContext(device)->state = state;
    status = WdfDeviceCreateDeviceInterface(device, &ANYKVM_DISPLAY_INTERFACE, nullptr);
    if (!NT_SUCCESS(status)) return status;
    status = IddCxDeviceInitialize(device);
    if (!NT_SUCCESS(status)) return status;
    WDF_IO_QUEUE_CONFIG queue;
    WDF_IO_QUEUE_CONFIG_INIT(&queue, WdfIoQueueDispatchManual);
    queue.PowerManaged = WdfFalse;
    status = WdfIoQueueCreate(device, &queue, WDF_NO_OBJECT_ATTRIBUTES, &state->controlQueue);
    if (!NT_SUCCESS(status)) return status;
    WDF_WORKITEM_CONFIG work;
    WDF_WORKITEM_CONFIG_INIT(&work, ControlWork);
    work.AutomaticSerialization = FALSE;
    WDF_OBJECT_ATTRIBUTES workAttr;
    WDF_OBJECT_ATTRIBUTES_INIT(&workAttr);
    workAttr.ParentObject = device;
    return WdfWorkItemCreate(&work, &workAttr, &state->controlWork);
}

_Use_decl_annotations_
NTSTATUS DeviceD0Entry(WDFDEVICE device, WDF_POWER_DEVICE_STATE) {
    return WdfObjectGet_DeviceContext(device)->state->Initialize();
}

NTSTATUS DeviceState::Initialize() {
    if (adapter) return STATUS_SUCCESS;
    IDDCX_ADAPTER_CAPS caps{};
    caps.Size = sizeof(caps);
    caps.MaxMonitorsSupported = 1;
    caps.EndPointDiagnostics.Size = sizeof(caps.EndPointDiagnostics);
    caps.EndPointDiagnostics.GammaSupport = IDDCX_FEATURE_IMPLEMENTATION_NONE;
    caps.EndPointDiagnostics.TransmissionType = IDDCX_TRANSMISSION_TYPE_WIRED_OTHER;
    caps.EndPointDiagnostics.pEndPointFriendlyName = L"AnyKVM Virtual Display";
    caps.EndPointDiagnostics.pEndPointManufacturerName = L"AnyKVM";
    caps.EndPointDiagnostics.pEndPointModelName = L"Remote Desktop";
    IDDCX_ENDPOINT_VERSION version{};
    version.Size = sizeof(version);
    version.MajorVer = 1;
    caps.EndPointDiagnostics.pFirmwareVersion = &version;
    caps.EndPointDiagnostics.pHardwareVersion = &version;
    WDF_OBJECT_ATTRIBUTES attr;
    WDF_OBJECT_ATTRIBUTES_INIT_CONTEXT_TYPE(&attr, DeviceContext);
    IDARG_IN_ADAPTER_INIT in{};
    in.WdfDevice = device;
    in.pCaps = &caps;
    in.ObjectAttributes = &attr;
    IDARG_OUT_ADAPTER_INIT out{};
    NTSTATUS status = IddCxAdapterInitAsync(&in, &out);
    if (NT_SUCCESS(status)) {
        adapter = out.AdapterObject;
        WdfObjectGet_DeviceContext(adapter)->state = this;
    }
    return status;
}

_Use_decl_annotations_
NTSTATUS AdapterInitFinished(IDDCX_ADAPTER adapter, const IDARG_IN_ADAPTER_INIT_FINISHED *args) {
    auto state = WdfObjectGet_DeviceContext(adapter)->state;
    state->ready.store(NT_SUCCESS(args->AdapterInitStatus));
    // No output exists until an AnyKVM session explicitly creates one.
    return STATUS_SUCCESS;
}

NTSTATUS DeviceState::Remove() {
    if (!monitor) return STATUS_SUCCESS;
    // IddCxMonitorDeparture destroys the monitor, including framework locks
    // used by swap-chain replacement. Stop/delete its child swap chain first
    // and reject assignments racing the departure before destroying the parent.
    WdfObjectGet_MonitorContext(monitor)->state->Retire();
    NTSTATUS status = IddCxMonitorDeparture(monitor);
    if (NT_SUCCESS(status)) {
        monitor = nullptr;
        mode = {};
        target = {};
    }
    return status;
}

NTSTATUS DeviceState::Configure(WDFFILEOBJECT file, ANYKVM_DISPLAY_MODE requested, ANYKVM_DISPLAY_TARGET *result) {
    if (!file || !AnyKVMDisplayValidMode(&requested)) return STATUS_INVALID_PARAMETER;
    if (!ready.load()) return STATUS_DEVICE_NOT_READY;
    if (owner && owner != file) return STATUS_SHARING_VIOLATION;
    if (monitor && !memcmp(&mode, &requested, sizeof(mode))) {
        *result = target;
        return STATUS_SUCCESS;
    }
    NTSTATUS status = Remove();
    if (!NT_SUCCESS(status)) return status;
    owner = file;

    WDF_OBJECT_ATTRIBUTES attr;
    WDF_OBJECT_ATTRIBUTES_INIT_CONTEXT_TYPE(&attr, MonitorContext);
    attr.EvtCleanupCallback = [](WDFOBJECT object) {
        delete WdfObjectGet_MonitorContext(object)->state;
    };
    IDDCX_MONITOR_INFO info{};
    info.Size = sizeof(info);
    info.MonitorType = DISPLAYCONFIG_OUTPUT_TECHNOLOGY_INDIRECT_WIRED;
    info.ConnectorIndex = 0;
    info.MonitorDescription.Size = sizeof(info.MonitorDescription);
    info.MonitorDescription.Type = IDDCX_MONITOR_DESCRIPTION_TYPE_EDID;
    // An EDID-less monitor advertises the client's exact mode in the callbacks.
    info.MonitorContainerId = {0x1eccba62, 0xac49, 0x4d69, {0xa4, 0x20, 0xad, 0x27, 0x1d, 0x8b, 0x13, 0x81}};
    IDARG_IN_MONITORCREATE in{};
    in.ObjectAttributes = &attr;
    in.pMonitorInfo = &info;
    IDARG_OUT_MONITORCREATE out{};
    status = IddCxMonitorCreate(adapter, &in, &out);
    if (!NT_SUCCESS(status)) return status;
    auto state = new (nothrow) MonitorState(requested);
    if (state) state->stats = stats;
    WdfObjectGet_MonitorContext(out.MonitorObject)->state = state;
    if (!state) {
        WdfObjectDelete(out.MonitorObject);
        return STATUS_INSUFFICIENT_RESOURCES;
    }
    IDARG_OUT_MONITORARRIVAL arrival{};
    status = IddCxMonitorArrival(out.MonitorObject, &arrival);
    if (!NT_SUCCESS(status)) {
        WdfObjectDelete(out.MonitorObject);
        return status;
    }
    monitor = out.MonitorObject;
    mode = requested;
    target = {ANYKVM_DISPLAY_VERSION, arrival.OsAdapterLuid.LowPart, arrival.OsAdapterLuid.HighPart, arrival.OsTargetId};
    *result = target;
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
void DeviceIoControl(WDFDEVICE device, WDFREQUEST request, size_t, size_t, ULONG) {
    auto state = WdfObjectGet_DeviceContext(device)->state;
    state->classQueue.store(WdfRequestGetIoQueue(request));
    // Transfer ownership away from the class queue before a work item waits
    // for its delivered requests to finish. Waiting inside this callback would
    // deadlock on the callback's own request.
    NTSTATUS status = WdfRequestForwardToIoQueue(request, state->controlQueue);
    if (!NT_SUCCESS(status)) WdfRequestComplete(request, status);
    else WdfWorkItemEnqueue(state->controlWork);
}

static void ProcessControl(DeviceState *state, WDFREQUEST request, size_t outputLength, size_t inputLength, ULONG code) {
    lock_guard<mutex> lock(state->control);
    auto file = WdfRequestGetFileObject(request);
    if (!file || WdfObjectGet_FileContext(file)->closing || WdfRequestIsCanceled(request)) {
        WdfRequestComplete(request, STATUS_CANCELLED);
        return;
    }
    ClassQueuePause paused(code == ANYKVM_DISPLAY_SET_MODE || code == ANYKVM_DISPLAY_REMOVE
        ? state->classQueue.load() : nullptr);
    NTSTATUS status = STATUS_INVALID_DEVICE_REQUEST;
    ULONG_PTR bytes = 0;
    if (code == ANYKVM_DISPLAY_STATS_QUERY) {
        ANYKVM_DISPLAY_STATS *output = nullptr;
        status = WdfRequestRetrieveOutputBuffer(request, sizeof(*output), reinterpret_cast<void **>(&output), nullptr);
        if (NT_SUCCESS(status)) {
            LARGE_INTEGER frequency{};
            QueryPerformanceFrequency(&frequency);
            auto &s = *state->stats;
            *output = {ANYKVM_DISPLAY_VERSION, s.vendor.load(), s.device.load(), s.software.load(),
                s.renderLuid.load(), UINT64(frequency.QuadPart), s.frames.load(), s.pending.load(),
                s.acquireTicks.load(), s.finishTicks.load(), s.intervalTicks.load(), s.intervalMax.load(),
                s.lateTicks.load(), s.lateMax.load()};
            bytes = sizeof(*output);
        }
    } else if (code == ANYKVM_DISPLAY_QUERY) {
        UINT32 *version = nullptr;
        status = WdfRequestRetrieveOutputBuffer(request, sizeof(*version), reinterpret_cast<void **>(&version), nullptr);
        if (NT_SUCCESS(status)) {
            *version = ANYKVM_DISPLAY_VERSION;
            bytes = sizeof(*version);
        }
    } else if (code == ANYKVM_DISPLAY_SET_MODE) {
        ANYKVM_DISPLAY_MODE *input = nullptr;
        ANYKVM_DISPLAY_TARGET *output = nullptr;
        if (inputLength != sizeof(*input) || outputLength < sizeof(*output)) status = STATUS_INVALID_PARAMETER;
        else {
            status = WdfRequestRetrieveInputBuffer(request, sizeof(*input), reinterpret_cast<void **>(&input), nullptr);
            // METHOD_BUFFERED input and output may alias. Copy before writing.
            ANYKVM_DISPLAY_MODE value{};
            if (NT_SUCCESS(status)) {
                value = *input;
                status = WdfRequestRetrieveOutputBuffer(request, sizeof(*output), reinterpret_cast<void **>(&output), nullptr);
            }
            if (NT_SUCCESS(status)) status = state->Configure(WdfRequestGetFileObject(request), value, output);
            if (NT_SUCCESS(status)) bytes = sizeof(*output);
        }
    } else if (code == ANYKVM_DISPLAY_REMOVE) {
        if (state->owner && state->owner != WdfRequestGetFileObject(request)) status = STATUS_ACCESS_DENIED;
        else {
            status = state->Remove();
            if (NT_SUCCESS(status)) state->owner = nullptr;
        }
    }
    WdfRequestCompleteWithInformation(request, status, bytes);
}

_Use_decl_annotations_
void ControlWork(WDFWORKITEM work) {
    auto device = reinterpret_cast<WDFDEVICE>(WdfWorkItemGetParentObject(work));
    auto state = WdfObjectGet_DeviceContext(device)->state;
    WDFREQUEST request;
    while (NT_SUCCESS(WdfIoQueueRetrieveNextRequest(state->controlQueue, &request))) {
        WDF_REQUEST_PARAMETERS parameters;
        WDF_REQUEST_PARAMETERS_INIT(&parameters);
        WdfRequestGetParameters(request, &parameters);
        auto &io = parameters.Parameters.DeviceIoControl;
        ProcessControl(state, request, io.OutputBufferLength, io.InputBufferLength, io.IoControlCode);
    }
}

_Use_decl_annotations_
void FileCleanup(WDFFILEOBJECT file) {
    auto state = WdfObjectGet_DeviceContext(WdfFileObjectGetDevice(file))->state;
    if (!state) return;
    lock_guard<mutex> lock(state->control);
    WdfObjectGet_FileContext(file)->closing = true;
    if (state->owner == file) {
        ClassQueuePause paused(state->classQueue.load());
        // Process termination also closes this handle and departs its monitor.
        if (!NT_SUCCESS(state->Remove())) {
            state->ready.store(false);
            WdfDeviceSetFailed(WdfFileObjectGetDevice(file), WdfDeviceFailedAttemptRestart);
        }
        state->owner = nullptr;
    }
}

_Use_decl_annotations_
NTSTATUS AdapterCommitModes(IDDCX_ADAPTER, const IDARG_IN_COMMITMODES *in) {
    for (UINT index = 0; index < in->PathCount; ++index) {
        const auto &path = in->pPaths[index];
        if (!(path.Flags & IDDCX_PATH_FLAGS_ACTIVE)) continue;
        auto state = WdfObjectGet_MonitorContext(path.MonitorObject)->state;
        if (!state->cursorEvent.IsValid()) {
            state->cursorEvent.Attach(CreateEvent(nullptr, FALSE, FALSE, nullptr));
            if (!state->cursorEvent.IsValid()) return STATUS_INSUFFICIENT_RESOURCES;
        }
        // A mode commit resets IddCx to software cursor composition. Keep the
        // pointer out of desktop pixels; AnyKVM reads its shape via User32 and
        // transmits it through the protocol cursor channel. No cursor is drawn
        // into this driver's consumed swap chain.
        IDARG_IN_SETUP_HWCURSOR cursor{};
        cursor.CursorInfo.Size = sizeof(cursor.CursorInfo);
        cursor.CursorInfo.ColorXorCursorSupport = IDDCX_XOR_CURSOR_SUPPORT_FULL;
        cursor.CursorInfo.AlphaCursorSupport = TRUE;
        cursor.CursorInfo.MaxX = 512;
        cursor.CursorInfo.MaxY = 512;
        cursor.hNewCursorDataAvailable = state->cursorEvent.Get();
        NTSTATUS status = IddCxMonitorSetupHardwareCursor(path.MonitorObject, &cursor);
        if (!NT_SUCCESS(status)) return status;
    }
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS ParseMonitorDescription(const IDARG_IN_PARSEMONITORDESCRIPTION *, IDARG_OUT_PARSEMONITORDESCRIPTION *) {
    return STATUS_NOT_SUPPORTED; // This driver creates only EDID-less monitors.
}

_Use_decl_annotations_
NTSTATUS MonitorDefaultModes(IDDCX_MONITOR monitor, const IDARG_IN_GETDEFAULTDESCRIPTIONMODES *in, IDARG_OUT_GETDEFAULTDESCRIPTIONMODES *out) {
    out->DefaultMonitorModeBufferOutputCount = 1;
    out->PreferredMonitorModeIdx = 0;
    if (!in->DefaultMonitorModeBufferInputCount) return STATUS_SUCCESS;
    auto mode = WdfObjectGet_MonitorContext(monitor)->state->mode;
    in->pDefaultMonitorModes[0] = CreateIddCxMonitorMode(mode.width, mode.height, mode.refresh_rate);
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS MonitorTargetModes(IDDCX_MONITOR monitor, const IDARG_IN_QUERYTARGETMODES *in, IDARG_OUT_QUERYTARGETMODES *out) {
    out->TargetModeBufferOutputCount = 1;
    if (!in->TargetModeBufferInputCount) return STATUS_SUCCESS;
    auto mode = WdfObjectGet_MonitorContext(monitor)->state->mode;
    in->pTargetModes[0] = CreateIddCxTargetMode(mode.width, mode.height, mode.refresh_rate);
    return STATUS_SUCCESS;
}

_Use_decl_annotations_
NTSTATUS MonitorAssignSwapChain(IDDCX_MONITOR monitor, const IDARG_IN_SETSWAPCHAIN *in) {
    auto state = WdfObjectGet_MonitorContext(monitor)->state;
    lock_guard<mutex> lock(state->processing);
    if (state->retiring) return STATUS_GRAPHICS_INDIRECT_DISPLAY_ABANDON_SWAPCHAIN;
    state->worker.reset();
    try {
        auto device = make_shared<Direct3DDevice>(in->RenderAdapterLuid);
        if (SUCCEEDED(device->Init())) {
            state->worker.reset(new SwapChainProcessor(in->hSwapChain, device, in->hNextSurfaceAvailable, state->stats));
            if (state->worker->Started()) return STATUS_SUCCESS;
            state->worker.reset();
        }
    } catch (const bad_alloc &) {}
    // Failed assignment has not transferred swap-chain ownership to the driver.
    return STATUS_GRAPHICS_INDIRECT_DISPLAY_ABANDON_SWAPCHAIN;
}

_Use_decl_annotations_
NTSTATUS MonitorUnassignSwapChain(IDDCX_MONITOR monitor) {
    auto state = WdfObjectGet_MonitorContext(monitor)->state;
    lock_guard<mutex> lock(state->processing);
    state->worker.reset();
    return STATUS_SUCCESS;
}
