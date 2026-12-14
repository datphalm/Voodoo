# Wave 0 | Windows amd64 preflight

Base and local main were both 42499e4d3ff1cb9382f185408fdb6a6e21a5339d. Started feat/universal-drivers at that commit. No downloads. Paths below were checked on the development host.

| Component | Findings |
| --- | --- |
| Compilers | C:\msys64\ucrt64\bin\gcc.exe and g++.exe 15.2.0 Rev13, objdump 2.46. C:\Users\letme\.cargo\bin\cargo.exe 1.100.0. C:\Program Files\Go\bin\go.exe go1.27.4 windows/amd64. |
| Vulkan | VULKAN_SDK=C:\VulkanSDK\1.4.363.0 with Bin\glslc.exe and Include\vulkan\vulkan.h. Also C:\msys64\ucrt64\bin\glslc.exe 2026.1, include\vulkan\vulkan.h and lib\libvulkan-1.dll.a. C:\Windows\System32\vulkan-1.dll present. |
| Windows graphics | C:\msys64\ucrt64\include has d3d11.h, dxgi.h, d3dcompiler.h and GL\glext.h. C:\Windows\System32\d3dcompiler_47.dll present. Device support requires live testing. |
| Java | C:\Program Files\Microsoft\jdk-17.0.21.102-hotspot has bin\java.exe and javac.exe 17.0.21.1, include\jvmti.h and include\win32\jni_md.h. There is no win32\jvmti_md.h in this JDK. Use both include directories. |
| CPython | C:\Users\letme\AppData\Local\Programs\Python\Python314 has python.exe 3.14.6 AMD64, Include\Python.h and python314.dll. Prepending UCRT64 to PATH selects a different Python 3.14.3 with libpython3.14.dll. |
| CLR | C:\Program Files\dotnet\dotnet.exe --list-sdks returned no entries. --version printed “No .NET SDKs were found.” Microsoft.NETCore.App 8.0.25 and 10.0.5 installed. C:\Windows\Microsoft.NET\Framework64\v4.0.30319\csc.exe available. UCRT64 include\corprof.h absent. |
| TLS | C:\msys64\ucrt64\include has sspi.h, security.h, winhttp.h, openssl\ssl.h. lib\libssl.a, libcrypto.a and import libraries present. bin\openssl.exe 3.6.1. |

## Shared VDP v1 contract

Frozen sources reviewed in docs/VDP_V1_SPEC.md and sdk/vdp/conformance. Use voodoo/sdk/vdp/go Serve on binary stdio. Frames have a four-byte little-endian byte count (1 to 1,048,576) and one strict UTF-8 JSON-RPC 2.0 object. Reject duplicate keys, unknown envelope fields, invalid Unicode, malformed or partial frames. Echo the signed 64-bit or string ID verbatim (128 encoded bytes max). Only event.emit may be initiated by the driver.

Authenticate vdp.hello version 1 first with VOODOO_VDP_SESSION and constant-time VOODOO_VDP_TOKEN validation. Never log or pass credentials to fixtures. Use distinct IDs native, gfx, vm, net. Declare unique supported methods with version 1. Provide graph.query, state.read, state.write, action.invoke and rollback. Advertise state.subscribe and state.unsubscribe only as a pair when supported. Use stable local node and receipt IDs, kind vdp. The host adds the provider prefix. Check expected as an optional non-null uint64 before mutation. Use -32001 for authentication failure then close, -32601 unsupported, -32602 invalid parameters or unknown receipt, -32000 other provider failures. Valid calls with invalid parameters leave the session open.

Save each inverse before mutation. Limit pending receipts to 4096, check for external changes, unwind newest first, reject replay, discard only after successful restoration. Persist inverses for durable changes. Restore on vdp.close (only empty params), EOF, corrupt input and failed replies. Reap children on every path. The host uses five-second call budgets. Use the frozen conformance suite for reference SDK checks and exercise each new executable separately via real host/registry and wire tests. Fixture-bound recipes use explicit driver actions pending core integration.
