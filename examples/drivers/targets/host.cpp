#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>

#include <bit>
#include <cstdio>
#include <filesystem>
#include <string>
#include <vector>

// A command-line host for a single local extension. An extension borrows the
// score for the duration of run() and must leave it unchanged on return.
using Run = int (*)(int argc, char **argv, int *score);

int wmain(int argc, wchar_t **argv) {
    constexpr int initial = 107;
    int score = initial;
    if (argc == 1) {
        std::printf("%d\n", score);
        return 0;
    }
    const std::filesystem::path library(argv[1]);
    if (!library.is_absolute() || library.root_name().native().size() != 2 ||
        library.extension() != L".dll") {
        std::fprintf(stderr, "Expected an absolute local DLL path\n");
        return 2;
    }
    std::vector<std::string> storage;
    std::vector<char *> args;
    storage.reserve(argc - 2);
    for (int i = 2; i < argc; ++i) {
        int n = WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, argv[i], -1, nullptr, 0, nullptr, nullptr);
        if (n <= 0) return 2;
        auto &arg = storage.emplace_back(n, '\0');
        if (WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, argv[i], -1, arg.data(), n, nullptr, nullptr) != n)
            return 2;
        args.push_back(arg.data());
    }
    args.push_back(nullptr);

    auto plugin = LoadLibraryExW(library.c_str(), nullptr,
                                 LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!plugin) {
        std::fprintf(stderr, "Could not load extension (%lu)\n", GetLastError());
        return 3;
    }
    auto run = std::bit_cast<Run>(GetProcAddress(plugin, "run"));
    int result = run ? run(argc - 2, args.data(), &score) : 4;
    if (!FreeLibrary(plugin)) return 5;
    if (score != initial) {
        std::fprintf(stderr, "Extension did not restore the initial score\n");
        return 6;
    }
    return result;
}
