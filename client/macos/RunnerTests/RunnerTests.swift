import XCTest

final class RunnerTests: XCTestCase {
  func testPlayerHost() throws {
    let host = Bundle.main
    XCTAssertEqual(host.bundleIdentifier, "dev.liteplay.liteplay")
    XCTAssertNotNil(host.object(forInfoDictionaryKey: "NSLocalNetworkUsageDescription"))
    let frameworks = try XCTUnwrap(host.privateFrameworksURL)
    let mpv = frameworks.appendingPathComponent("Mpv.framework/Mpv")
    XCTAssertTrue(FileManager.default.isReadableFile(atPath: mpv.path))
  }
}
