use super::*;

#[tokio::test]
async fn upgrade_stops_quic_admission_without_waiting_for_drain() -> Result<()> {
    let (stop_tx, stop_rx) = oneshot::channel();
    let (admission_tx, admission_rx) = watch::channel(false);
    let (done_tx, done_rx) = watch::channel(false);
    let control = DrainControl {
        stop: Arc::new(Mutex::new(Some(stop_tx))),
        admission_stopped: admission_rx,
        done: done_rx,
        fast: Arc::new(std::sync::atomic::AtomicBool::new(false)),
    };
    let mut upgrade = tokio::spawn(control.clone().stop_admission());
    tokio::time::timeout(Duration::from_secs(1), stop_rx).await??;
    // Signal delivery cannot be mistaken for acceptance-loop shutdown.
    assert!(
        tokio::time::timeout(Duration::from_millis(30), &mut upgrade)
            .await
            .is_err()
    );
    admission_tx.send(true)?;
    upgrade.await??;
    assert!(!*control.done.borrow());
    control.begin_drain(); // repeat signalling is harmless
    let mut draining = Box::pin(control.drain());
    // Poll in this task instead of assuming Tokio schedules a spawned task
    // before a short timeout (which could conceal a regression to immediate
    // drain completion).
    assert!(futures_util::poll!(draining.as_mut()).is_pending());
    done_tx.send(true)?;
    tokio::time::timeout(Duration::from_secs(1), draining).await?;
    Ok(())
}

#[tokio::test]
async fn upgrade_rejects_quic_admission_without_acknowledgement() -> Result<()> {
    let (stop_tx, stop_rx) = oneshot::channel();
    let (admission_tx, admission_rx) = watch::channel(false);
    let (_, done_rx) = watch::channel(false);
    let control = DrainControl {
        stop: Arc::new(Mutex::new(Some(stop_tx))),
        admission_stopped: admission_rx,
        done: done_rx,
        fast: Arc::new(std::sync::atomic::AtomicBool::new(false)),
    };
    drop(admission_tx);
    assert!(control.stop_admission().await.is_err());
    tokio::time::timeout(Duration::from_secs(1), stop_rx).await??;
    Ok(())
}

#[test]
fn h3_request_framing_rejects_conflicting_lengths_and_hop_headers() {
    let authority: http::uri::Authority = "example.test".parse().unwrap();
    let mut headers = http::HeaderMap::new();
    headers.append(CONTENT_LENGTH, "128".parse().unwrap());
    headers.append(CONTENT_LENGTH, "128".parse().unwrap());
    assert_eq!(validate_fields(&headers, &authority), Ok(Some(128)));
    headers.append(CONTENT_LENGTH, "129".parse().unwrap());
    assert_eq!(
        validate_fields(&headers, &authority),
        Err(http::StatusCode::BAD_REQUEST)
    );
    headers.remove(CONTENT_LENGTH);
    headers.insert("transfer-encoding", "chunked".parse().unwrap());
    assert_eq!(
        validate_fields(&headers, &authority),
        Err(http::StatusCode::BAD_REQUEST)
    );
    headers.remove("transfer-encoding");
    headers.insert(HOST, "other.test".parse().unwrap());
    assert_eq!(
        validate_fields(&headers, &authority),
        Err(http::StatusCode::BAD_REQUEST)
    );
}

#[test]
fn staging_budget_tracks_the_last_shared_body_slice() {
    let pool = Arc::new(tokio::sync::Semaphore::new(STAGING_BUDGET));
    let data = vec![9; STAGING_UNIT + 1];
    // Reserve only the number of staging units held by this bounded body.
    let units = data.len().div_ceil(STAGING_UNIT);
    let reserve = || Some(pool.clone().try_acquire_many_owned(units as u32).unwrap());
    let start = data.as_ptr();
    let mut body = finish_staging(data, reserve());
    assert_eq!(body.as_ptr(), start);
    let first = body.split_to(STAGING_UNIT);
    let retained = first.clone();
    drop(first);
    drop(body);
    assert_eq!(pool.available_permits(), STAGING_BUDGET - units);
    drop(retained);
    assert_eq!(pool.available_permits(), STAGING_BUDGET);

    // An empty staged body must not retain a capacity reservation.
    let empty = finish_staging(Vec::new(), reserve());
    assert!(empty.is_empty());
    assert_eq!(pool.available_permits(), STAGING_BUDGET);
}
