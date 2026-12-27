use std::process::Stdio;
use std::time::Duration;
use tokio::io::{AsyncBufReadExt, AsyncReadExt, BufReader};
use tokio::net::TcpListener;
use tokio::process::Command;

#[tokio::test]
async fn https_controller_reaches_wss_handshake_in_a_fresh_process() {
    // Only the WSS client needs the process default. Heartbeats can work even
    // when this task panics, so exercise the binary before any test installs one.
    let controller = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("https://{}", controller.local_addr().unwrap());
    let mut dns = Command::new(env!("CARGO_BIN_EXE_openflare-dns"))
        .env_clear()
        .args(["serve", "--controller-url", &url, "--token", "test"])
        .args(["--listen", "127.0.0.1:0", "--cache-dir=", "--geoip-dir="])
        .stdout(Stdio::piped())
        .kill_on_drop(true)
        .spawn()
        .unwrap();
    let mut logs = BufReader::new(dns.stdout.take().unwrap()).lines();
    let handshake = async {
        loop {
            tokio::select! {
                incoming = controller.accept() => {
                    let (mut socket, _) = incoming.unwrap();
                    // Close after ClientHello. A provider panic closes the socket
                    // before this first TLS record and never reaches the retry loop.
                    let mut hello = [0; 6];
                    socket.read_exact(&mut hello).await.expect("missing TLS ClientHello");
                    assert_eq!((hello[0], hello[5]), (22, 1));
                }
                line = logs.next_line() => {
                    let line = line.unwrap().expect("DNS process exited");
                    if line.contains("ws connect error:") {
                        break;
                    }
                }
            }
        }
    };
    tokio::time::timeout(Duration::from_secs(5), handshake)
        .await
        .expect("WSS task did not report a handshake error");
    dns.kill().await.unwrap();
}
