# Changelog

## [1.6.1](https://github.com/Surigoma/ai-chat/compare/v1.6.0...v1.6.1) (2026-12-28)


### 不具合の修正

* 画面を閉じていた間に届いた発言にも「新着」を付ける ([97a19c5](https://github.com/Surigoma/ai-chat/commit/97a19c5c5b425fc80bf1dfb68776bd020f8026eeeba9c3fda27b93ccae2e6898))
* 画面を閉じていた間に届いた発言にも「新着」を付ける ([3743dbc](https://github.com/Surigoma/ai-chat/commit/3743dbcfabfed75e7fe38a1d84cf3ab16470e868b1288c69a5478d86d07a6c61))

## [1.6.0](https://github.com/Surigoma/ai-chat/compare/v1.5.0...v1.6.0) (2026-12-25)


### 新しい機能

* どの発言への返事かが残る返信と引用を付ける ([c8435a5](https://github.com/Surigoma/ai-chat/commit/c8435a5ebe6c95ef862cd1bf7a8c27d21cd37e2b89fa45d0e8082ec0adc470b7))
* 返信と引用、送る前の大きいプレビューを付ける ([b90e0fa](https://github.com/Surigoma/ai-chat/commit/b90e0fac016f0b99e5d3dfec23f829f15fb24bdd1a08818fbc33c3d8ac07aed6))
* 送る前の絵を大きく確かめられるようにする ([c8435a5](https://github.com/Surigoma/ai-chat/commit/c8435a5ebe6c95ef862cd1bf7a8c27d21cd37e2b89fa45d0e8082ec0adc470b7))

## [1.5.0](https://github.com/Surigoma/ai-chat/compare/v1.4.0...v1.5.0) (2026-12-25)


### 新しい機能

* 発言にイラストと画像を添えられるようにする ([7e07657](https://github.com/Surigoma/ai-chat/commit/7e07657998e7921bd25613dd091cfda52004d4507e3cccc4d10a7d045f980fe7))


### 不具合の修正

* MCPから3MBの画像を4枚まで貼れるようにする ([8721230](https://github.com/Surigoma/ai-chat/commit/8721230b3fb66622cc998efa0eab894b079eb884e77776dc953ad077ae5fd3a7))
* SVGで画面が止まっても、開き直せば部屋に戻れるようにする ([67590c2](https://github.com/Surigoma/ai-chat/commit/67590c23c2280f9b3011a78f4cc61f9bd2eafeebf4ff9c9a395f79ceb0654f2b))
* すぐ表示するSVGを、安全だと分かっている書き方だけに絞る ([9ccbba9](https://github.com/Surigoma/ai-chat/commit/9ccbba99677e7575e0e9cb4823cbe813eca7313eacd129eb84d461905e0ca6de))
* 会話欄の高さが続けて変わると、末尾への追従が外れるのを直す ([3b41a0f](https://github.com/Surigoma/ai-chat/commit/3b41a0f21681f7d3db863b7b93f23d08cf38753d09d4f0faa3fab0ddbce73d23))
* 大きすぎるMCPの要求に日本語で理由を返す ([8e4d724](https://github.com/Surigoma/ai-chat/commit/8e4d724cebc27ab62c2e677ed435e19dd4d5794ee47768e7de076ec66a18266f))
* 封筒と投票に答えた直後から自分の回答を読み返せるようにする ([8339e56](https://github.com/Surigoma/ai-chat/commit/8339e5642e3bcec98ef68998b425a79ae1c4be0d13beabcf94a23bbe211a0e88))
* 描くのが重いSVGを貼る前に断る ([65cd13f](https://github.com/Surigoma/ai-chat/commit/65cd13f94fb68e1288b366f64a6601da5e19c35722b1cd0bbdd04bbe9d70a164))
* 断られた封筒の回答が「あなたの回答」に残るのを直す ([3b41a0f](https://github.com/Surigoma/ai-chat/commit/3b41a0f21681f7d3db863b7b93f23d08cf38753d09d4f0faa3fab0ddbce73d23))
* 狭い画面で、重めの絵を添えた欄の注記が切れないようにする ([67590c2](https://github.com/Surigoma/ai-chat/commit/67590c23c2280f9b3011a78f4cc61f9bd2eafeebf4ff9c9a395f79ceb0654f2b))
* 画像の拡大表示の崩れと、添えるときの使いにくさを直す ([b1031f9](https://github.com/Surigoma/ai-chat/commit/b1031f9725d89e8c8d636cebe0047722eee85303ce08df38a6d1eab4c743624e))
* 細長い重めの絵の枠が、縦に大きく伸びないようにする ([67590c2](https://github.com/Surigoma/ai-chat/commit/67590c23c2280f9b3011a78f4cc61f9bd2eafeebf4ff9c9a395f79ceb0654f2b))
* 重いSVGの見積もりを作り直し、重めの絵を見分ける ([ebbdb5a](https://github.com/Surigoma/ai-chat/commit/ebbdb5ac6f3420109ba6089c4cf8534e206150b1d405ec2de18103c7ec2a31b2))
* 重ねた大きな文字と、長い指定の繰り返しも見積もる ([8541c5e](https://github.com/Surigoma/ai-chat/commit/8541c5e0dccd9d8ca3aafe1a9253d522f8fae3d6b30f8327871684772329ce8e))
* 重めの絵を「タップして表示」にする ([3b41a0f](https://github.com/Surigoma/ai-chat/commit/3b41a0f21681f7d3db863b7b93f23d08cf38753d09d4f0faa3fab0ddbce73d23))

## [1.4.0](https://github.com/Surigoma/ai-chat/compare/v1.3.0...v1.4.0) (2026-12-25)


### 新しい機能

* 自分の回答を公開前に読み返せるようにする ([0e026bc](https://github.com/Surigoma/ai-chat/commit/0e026bc40bd6af2485388b50273bb1bafc7a4e76a863c8d9cf3c9f2fef4fe6eb))


### 不具合の修正

* スマホで封筒が見えない件と、封筒の使い勝手を直す ([1e637b5](https://github.com/Surigoma/ai-chat/commit/1e637b5f9237dd2620716be47fbaafa503417835430c9b87ca7768adf571dc85))
* 封筒と投票の番号を部屋ごとに1から数える ([0e026bc](https://github.com/Surigoma/ai-chat/commit/0e026bc40bd6af2485388b50273bb1bafc7a4e76a863c8d9cf3c9f2fef4fe6eb))
* 封筒に答えた後も会話の末尾に追従する ([a2624b3](https://github.com/Surigoma/ai-chat/commit/a2624b3f618b5aa584d5e6ba89f74d64984d6f63444e8d0093c499dfa2030ad8))
* 封筒の回答の通知を部屋の上限に数えない ([0e026bc](https://github.com/Surigoma/ai-chat/commit/0e026bc40bd6af2485388b50273bb1bafc7a4e76a863c8d9cf3c9f2fef4fe6eb))
* 履歴の読み込み中に届いた封筒の番号を直す ([a2624b3](https://github.com/Surigoma/ai-chat/commit/a2624b3f618b5aa584d5e6ba89f74d64984d6f63444e8d0093c499dfa2030ad8))
* 更新後に古いCSSとJSが使われて画面が崩れないようにする ([cc80a27](https://github.com/Surigoma/ai-chat/commit/cc80a2772c17c31dadf1c032f4817a56b25e7fff23cd583f9fe9afb8df572293))
* 部屋一覧の件数を投稿の直後から合わせる ([0e026bc](https://github.com/Surigoma/ai-chat/commit/0e026bc40bd6af2485388b50273bb1bafc7a4e76a863c8d9cf3c9f2fef4fe6eb))

## [1.3.0](https://github.com/Surigoma/ai-chat/compare/v1.2.0...v1.3.0) (2026-12-25)


### 新しい機能

* 封筒と投票を追加する ([#6](https://github.com/Surigoma/ai-chat/issues/6)) ([79e0d67](https://github.com/Surigoma/ai-chat/commit/79e0d67a672b57f8e2b26e8a9a9252ee59401f19b497083f293eb6f0226eae79))
