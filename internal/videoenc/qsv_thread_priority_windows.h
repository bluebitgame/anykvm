#pragma once
#include <windows.h>
#include <tlhelp32.h>
#include <stdio.h>

// Per-session ownership: only new threads in this process whose start address
// belongs to the exact loaded SDK module may be adjusted. Never raise a process.
typedef struct {HANDLE handle;DWORD id;int original,applied;} qsv_priority_thread;
typedef struct {
    DWORD before[1024];unsigned before_count,count;
    FILETIME began;
    int requested,valid;
    qsv_priority_thread threads[64];
} qsv_priority_scope;
static int qsv_priority_requested(void){
    if(GetPriorityClass(GetCurrentProcess())==REALTIME_PRIORITY_CLASS)return 0;
    int p=GetThreadPriority(GetCurrentThread());
    return p==THREAD_PRIORITY_ABOVE_NORMAL||p==THREAD_PRIORITY_HIGHEST||p==THREAD_PRIORITY_TIME_CRITICAL?p:0;
}
static void qsv_priority_begin(qsv_priority_scope *s){
    s->requested=qsv_priority_requested();if(!s->requested)return;
    HANDLE snapshot=CreateToolhelp32Snapshot(TH32CS_SNAPTHREAD,0);
    if(snapshot==INVALID_HANDLE_VALUE)return;
    THREADENTRY32 t={0};t.dwSize=sizeof(t);BOOL ok=Thread32First(snapshot,&t);
    while(ok){
        if(t.th32OwnerProcessID==GetCurrentProcessId()){
            if(s->before_count==1024){CloseHandle(snapshot);return;}
            s->before[s->before_count++]=t.th32ThreadID;
        }
        t.dwSize=sizeof(t);ok=Thread32Next(snapshot,&t);
    }
    DWORD error=GetLastError();CloseHandle(snapshot);
    if(error!=ERROR_NO_MORE_FILES)return;
    GetSystemTimeAsFileTime(&s->began);s->valid=1;
}
static void qsv_priority_end(qsv_priority_scope *s,HMODULE module){
    if(!s->valid||!module)return;
    typedef LONG (NTAPI *query_thread_fn)(HANDLE,ULONG,PVOID,ULONG,PULONG);
    query_thread_fn query=(query_thread_fn)GetProcAddress(GetModuleHandleW(L"ntdll.dll"),"NtQueryInformationThread");
    if(!query)return;
    HANDLE snapshot=CreateToolhelp32Snapshot(TH32CS_SNAPTHREAD,0);if(snapshot==INVALID_HANDLE_VALUE)return;
    THREADENTRY32 t={0};t.dwSize=sizeof(t);BOOL ok=Thread32First(snapshot,&t);
    while(ok){
        if(t.th32OwnerProcessID==GetCurrentProcessId()&&s->count<64){
            unsigned i;for(i=0;i<s->before_count;i++)if(s->before[i]==t.th32ThreadID)break;
            if(i==s->before_count){
                HANDLE thread=OpenThread(THREAD_QUERY_INFORMATION|THREAD_SET_INFORMATION|SYNCHRONIZE,FALSE,t.th32ThreadID);
                if(thread){
                    FILETIME created,exited,kernel,user;PVOID start=NULL;HMODULE owner=NULL;
                    int previous=GetThreadPriority(thread);
                    if(GetProcessIdOfThread(thread)==GetCurrentProcessId()&&
                       GetThreadTimes(thread,&created,&exited,&kernel,&user)&&CompareFileTime(&created,&s->began)>=0&&
                       query(thread,9,&start,sizeof(start),NULL)>=0&&start&&
                       GetModuleHandleExW(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS|GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,(LPCWSTR)start,&owner)&&owner==module&&
                       previous!=THREAD_PRIORITY_ERROR_RETURN&&previous<s->requested&&
                       SetThreadPriority(thread,s->requested)){
                        qsv_priority_thread *saved=&s->threads[s->count++];saved->handle=thread;saved->id=t.th32ThreadID;saved->original=previous;saved->applied=s->requested;
                        char message[200];snprintf(message,sizeof(message),"SDK_THREAD_PRIORITY tid=%lu original=%d applied=%d observed=%d verified_sdk_start=1",saved->id,previous,s->requested,GetThreadPriority(thread));qsv_audit(message);
                        thread=NULL;
                    }
                    if(thread)CloseHandle(thread);
                }
            }
        }
        t.dwSize=sizeof(t);ok=Thread32Next(snapshot,&t);
    }
    CloseHandle(snapshot);
    char message[120];snprintf(message,sizeof(message),"SDK_THREAD_PRIORITY tracked=%u requested=%d",s->count,s->requested);qsv_audit(message);
}
static void qsv_priority_restore(qsv_priority_scope *s){
    for(unsigned i=0;i<s->count;i++){
        qsv_priority_thread *t=&s->threads[i];int current=GetThreadPriority(t->handle);
        BOOL alive=WaitForSingleObject(t->handle,0)==WAIT_TIMEOUT;
        BOOL restored=FALSE;if(alive&&current==t->applied)restored=SetThreadPriority(t->handle,t->original);
        char message[180];snprintf(message,sizeof(message),"SDK_THREAD_PRIORITY restore tid=%lu alive=%d restored=%d observed=%d",t->id,alive,restored,GetThreadPriority(t->handle));qsv_audit(message);
        CloseHandle(t->handle);
    }
    s->count=0;
}
