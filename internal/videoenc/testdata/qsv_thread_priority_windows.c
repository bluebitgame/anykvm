#include <windows.h>
#include <stdio.h>
static void qsv_audit(const char *s){puts(s);}
#include "../qsv_thread_priority_windows.h"
#define REQUIRE(x) do{if(!(x)){fprintf(stderr,"FAILED line %d: %s\n",__LINE__,#x);return 1;}}while(0)
static DWORD WINAPI sleeper(void *e){WaitForSingleObject(e,INFINITE);return 0;}
int main(void){
 HANDLE event=CreateEventW(NULL,TRUE,FALSE,NULL);REQUIRE(event);
 HANDLE existing=CreateThread(NULL,0,sleeper,event,0,NULL);REQUIRE(existing);
 REQUIRE(SetThreadPriority(GetCurrentThread(),THREAD_PRIORITY_TIME_CRITICAL));
 qsv_priority_scope scope={0};qsv_priority_begin(&scope);REQUIRE(scope.valid);
 HANDLE fresh=CreateThread(NULL,0,sleeper,event,0,NULL);REQUIRE(fresh);
 qsv_priority_end(&scope,GetModuleHandleW(L"ntdll.dll"));
 REQUIRE(scope.count==0&&GetThreadPriority(fresh)==0&&GetThreadPriority(existing)==0);
 qsv_priority_end(&scope,GetModuleHandleW(NULL));
 REQUIRE(scope.count==1&&GetThreadPriority(fresh)==15&&GetThreadPriority(existing)==0);
 qsv_priority_restore(&scope);REQUIRE(GetThreadPriority(fresh)==0&&scope.count==0);
 qsv_priority_end(&scope,GetModuleHandleW(NULL));REQUIRE(scope.count==1);
 REQUIRE(SetThreadPriority(fresh,THREAD_PRIORITY_ABOVE_NORMAL));
 qsv_priority_restore(&scope);REQUIRE(GetThreadPriority(fresh)==THREAD_PRIORITY_ABOVE_NORMAL);
 REQUIRE(GetThreadPriority(existing)==0);
 SetEvent(event);WaitForSingleObject(existing,5000);WaitForSingleObject(fresh,5000);
 CloseHandle(fresh);CloseHandle(existing);CloseHandle(event);
 puts("PASS: existing/foreign threads untouched; owned thread restored; external priority change preserved");
 return 0;
}
