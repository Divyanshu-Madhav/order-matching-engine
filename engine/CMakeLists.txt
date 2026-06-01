cmake_minimum_required(VERSION 3.20)
project(matching_engine CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)
set(CMAKE_EXPORT_COMPILE_COMMANDS ON)

if(NOT CMAKE_BUILD_TYPE)
    set(CMAKE_BUILD_TYPE Release)
endif()

add_compile_options(-Wall -Wextra -Wpedantic)
if(CMAKE_BUILD_TYPE STREQUAL "Release")
    # -O3 only; container builds set OME_NATIVE=OFF so the binary stays portable.
    # Local benchmarks can pass -DOME_NATIVE=ON for -march=native.
    add_compile_options(-O3)
    option(OME_NATIVE "Enable -march=native (non-portable binary)" OFF)
    if(OME_NATIVE)
        add_compile_options(-march=native)
    endif()
endif()

include_directories(include)

# Core engine library
add_library(engine_core
    src/order_book.cpp
    src/matching_engine.cpp
)
target_include_directories(engine_core PUBLIC include)

# Engine CLI / benchmark binary
add_executable(engine_bench src/main_bench.cpp)
target_link_libraries(engine_bench PRIVATE engine_core)

# Long-lived TCP server used by the API/WS layers
add_executable(engine_server src/engine_server.cpp)
target_link_libraries(engine_server PRIVATE engine_core)
find_package(Threads REQUIRED)
target_link_libraries(engine_server PRIVATE Threads::Threads)

# Tests via GoogleTest (FetchContent)
include(FetchContent)
FetchContent_Declare(
    googletest
    URL https://github.com/google/googletest/archive/refs/tags/v1.14.0.tar.gz
)
FetchContent_MakeAvailable(googletest)

enable_testing()
add_executable(engine_tests
    tests/test_order_book.cpp
    tests/test_matching_engine.cpp
)
target_link_libraries(engine_tests PRIVATE engine_core GTest::gtest_main)

include(GoogleTest)
gtest_discover_tests(engine_tests)
