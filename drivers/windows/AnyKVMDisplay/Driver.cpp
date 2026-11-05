// Copyright (c) Microsoft Corporation. Portions adapted from Windows-driver-samples.
// Licensed under the Microsoft Public License; see LICENSE-MS-PL.txt.
#include "Driver.h"

using namespace AnyKVM;
using namespace Microsoft::WRL;
using namespace std;

struct MonitorState {
    ANYKVM_DISPLAY_MODE mode;
    mutex processing;
    unique_ptr<SwapChainProcessor> worker;
    explicit MonitorState(ANYKVM_DISPLAY_MODE value) : mode(value) {}
};

struct DeviceState {
    WDFDEVICE device;
    IDDCX_ADAPTER adapter = nullptr;
    IDDCX_MONITOR monitor = nullptr;
    WDFFILEOBJECT owner = nullptr;
    atomic<bool> ready{false};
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
WDF_DECLARE_CONTEXT_TYPE(DeviceContext);
WDF_DECLARE_CONTEXT_TYPE(MonitorContext);

extern "C" DRIVER_INITIALIZE DriverEntry;
EVT_WDF_DRIVER_DEVICE_ADD DeviceAdd;
EVT_WDF_DEVICE_D0_ENTRY DeviceD0Entry;
EVT_WDF_FILE_CLEANUP FileCleanup;
EVT_IDD_CX_DEVICE_IO_CONTROL DeviceIoControl;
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

SwapChainProcessor::SwapChainProcessor(IDDCX_SWAPCHAIN hSwapChain, shared_ptr<Direct3DDevice> Device, HANDLE NewFrameEvent)
    : m_hSwapChain(hSwapChain), m_Device(Device), m_hAvailableBufferEvent(NewFrameEvent)
{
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

    // Acquire and release buffers in a loop
    for (;;)
    {
        if (WaitForSingleObject(m_hTerminateEvent.Get(), 0) == WAIT_OBJECT_0) break;
        ComPtr<IDXGIResource> AcquiredBuffer;

        // Ask for the next buffer from the producer
        IDARG_OUT_RELEASEANDACQUIREBUFFER Buffer = {};
        hr = IddCxSwapChainReleaseAndAcquireBuffer(m_hSwapChain, &Buffer);

        // AcquireBuffer immediately returns STATUS_PENDING if no buffer is yet available
        if (hr == E_PENDING)
        {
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
    WdfDeviceInitSetFileObjectConfig(init, &files, WDF_NO_OBJECT_ATTRIBUTES);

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
    return IddCxDeviceInitialize(device);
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
void DeviceIoControl(WDFDEVICE device, WDFREQUEST request, size_t outputLength, size_t inputLength, ULONG code) {
    auto state = WdfObjectGet_DeviceContext(device)->state;
    lock_guard<mutex> lock(state->control);
    NTSTATUS status = STATUS_INVALID_DEVICE_REQUEST;
    ULONG_PTR bytes = 0;
    if (code == ANYKVM_DISPLAY_QUERY) {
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
void FileCleanup(WDFFILEOBJECT file) {
    auto state = WdfObjectGet_DeviceContext(WdfFileObjectGetDevice(file))->state;
    if (!state) return;
    lock_guard<mutex> lock(state->control);
    if (state->owner == file) {
        // Process termination also closes this handle and departs its monitor.
        if (!NT_SUCCESS(state->Remove())) {
            state->ready.store(false);
            WdfDeviceSetFailed(WdfFileObjectGetDevice(file), WdfDeviceFailedAttemptRestart);
        }
        state->owner = nullptr;
    }
}

_Use_decl_annotations_
NTSTATUS AdapterCommitModes(IDDCX_ADAPTER, const IDARG_IN_COMMITMODES *) { return STATUS_SUCCESS; }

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
    state->worker.reset();
    try {
        auto device = make_shared<Direct3DDevice>(in->RenderAdapterLuid);
        if (SUCCEEDED(device->Init())) {
            state->worker.reset(new SwapChainProcessor(in->hSwapChain, device, in->hNextSurfaceAvailable));
            if (state->worker->Started()) return STATUS_SUCCESS;
            state->worker.reset();
        }
    } catch (const bad_alloc &) {}
    WdfObjectDelete(in->hSwapChain);
    return STATUS_SUCCESS; // IddCx will supply a fresh swap chain.
}

_Use_decl_annotations_
NTSTATUS MonitorUnassignSwapChain(IDDCX_MONITOR monitor) {
    auto state = WdfObjectGet_MonitorContext(monitor)->state;
    lock_guard<mutex> lock(state->processing);
    state->worker.reset();
    return STATUS_SUCCESS;
}
