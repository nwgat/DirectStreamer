use dolby_vision::rpu::ConversionMode;
use dolby_vision::rpu::dovi_rpu::DoviRpu;
use jni::objects::{JByteArray, JClass};
use jni::sys::jbyteArray;
use jni::JNIEnv;

/// Converts a single Dolby Vision UNSPEC62 (RPU) HEVC NALU from Profile 7 to Profile 8.1
/// using libdovi ConversionMode::To81 (equivalent to `dovi_tool -m 2`).
///
/// Input: raw NALU bytes WITHOUT start code or length prefix (starts with 0x7C 0x01 for UNSPEC62).
/// Returns: rewritten UNSPEC62 NALU bytes (without start code/length prefix), or null on error.
#[no_mangle]
pub extern "system" fn Java_ninja_nwgat_directstreamer_player_DoviBridge_nativeConvertRpuToP81<
    'local,
>(
    env: JNIEnv<'local>,
    _class: JClass<'local>,
    nalu: JByteArray<'local>,
) -> jbyteArray {
    let input = match env.convert_byte_array(nalu) {
        Ok(bytes) => bytes,
        Err(_) => return std::ptr::null_mut(),
    };

    match convert_rpu_p7_to_p81(&input) {
        Some(output) => match env.byte_array_from_slice(&output) {
            Ok(arr) => arr.into_raw(),
            Err(_) => std::ptr::null_mut(),
        },
        None => std::ptr::null_mut(),
    }
}

fn convert_rpu_p7_to_p81(nalu: &[u8]) -> Option<Vec<u8>> {
    // Strip the 0x7C 0x01 HEVC UNSPEC62 NALU header if present?
    // DoviRpu::parse_unspec62_nalu expects the full UNSPEC62 NALU starting with 0x7C 0x01.
    let mut rpu = DoviRpu::parse_unspec62_nalu(nalu).ok()?;

    // Profile 7 (vdr_rpu_profile == 1 is P7/P8; mode 2 strips FEL luma/chroma mapping and sets P8.1).
    // Calling convert_with_mode on an already-8.1 RPU is a safe no-op in dolby_vision >= 1.6.2.
    rpu.convert_with_mode(ConversionMode::To81).ok()?;

    let out = rpu.write_hevc_unspec62_nalu().ok()?;
    Some(out)
}
