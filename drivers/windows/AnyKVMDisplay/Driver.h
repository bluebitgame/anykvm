// Copyright (c) Microsoft Corporation. Portions adapted from Windows-driver-samples.
// Licensed under the Microsoft Public License; see LICENSE-MS-PL.txt.
#pragma once
#define NOMINMAX
#include <windows.h>
#include <bugcodes.h>
#include <wudfwdm.h>
#include <wdf.h>
#include <iddcx.h>
#include <dxgi1_5.h>
#include <d3d11_2.h>
#include <avrt.h>
#include <wrl.h>
#include <memory>
#include <mutex>
#include <atomic>
#include <new>
#include <cstring>
#include "Protocol.h"

namespace Microsoft { namespace WRL { namespace Wrappers {
    typedef HandleT<HandleTraits::HANDLENullTraits> Thread;
}}}
namespace AnyKVM {
        struct FrameStatistics {
            std::atomic<UINT32> vendor{0}, device{0}, software{0};
            std::atomic<UINT64> renderLuid{0}, frames{0}, pending{0}, acquireTicks{0}, finishTicks{0};
            std::atomic<UINT64> intervalTicks{0}, intervalMax{0}, lateTicks{0}, lateMax{0};
        };
        struct Direct3DDevice
        {
            Direct3DDevice(LUID AdapterLuid);
            Direct3DDevice();
            HRESULT Init();

            LUID AdapterLuid;
            Microsoft::WRL::ComPtr<IDXGIFactory5> DxgiFactory;
            Microsoft::WRL::ComPtr<IDXGIAdapter1> Adapter;
            Microsoft::WRL::ComPtr<ID3D11Device> Device;
            Microsoft::WRL::ComPtr<ID3D11DeviceContext> DeviceContext;
        };

        /// <summary>
        /// Manages a thread that consumes buffers from an indirect display swap-chain object.
        /// </summary>
        class SwapChainProcessor
        {
        public:
            SwapChainProcessor(IDDCX_SWAPCHAIN hSwapChain, std::shared_ptr<Direct3DDevice> Device, HANDLE NewFrameEvent, std::shared_ptr<FrameStatistics> Stats);
            ~SwapChainProcessor();

            bool Started() const { return m_hThread.Get() != nullptr; }

        private:
            static DWORD CALLBACK RunThread(LPVOID Argument);

            void Run();
            void RunCore();

            IDDCX_SWAPCHAIN m_hSwapChain;
            std::shared_ptr<FrameStatistics> m_Stats;
            std::shared_ptr<Direct3DDevice> m_Device;
            HANDLE m_hAvailableBufferEvent;
            Microsoft::WRL::Wrappers::Thread m_hThread;
            Microsoft::WRL::Wrappers::Event m_hTerminateEvent;
        };


}
