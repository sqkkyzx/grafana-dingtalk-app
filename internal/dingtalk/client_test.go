package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testClientID     = "example-app"
	testClientSecret = "example-secret"
	testToken        = "example-access-token"
	testTemplateID   = "example-template"
	testTrackingID   = "example-tracking"
	testGroupID      = "cid-example+3="
	tokenResponse    = `{"accessToken":"example-access-token","expireIn":7200}`
	deliverResponse  = `{"success":true,"result":{"outTrackId":"example-tracking","deliverResults":[{"spaceType":"IM_GROUP","spaceId":"cid-example+3=","success":true}]}}`
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := New(testClientID, testClientSecret)
	client.baseURL = server.URL
	return client
}

func decodeRequest(t *testing.T, r *http.Request, method string, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
		t.Errorf("decode request: %v", err)
		return
	}
	if r.Method != method || r.Header.Get("Content-Type") != "application/json" || !reflect.DeepEqual(got, want) {
		t.Errorf("unexpected request %s %s: %#v", r.Method, r.URL.Path, got)
	}
}

func TestCheckAndSend(t *testing.T) {
	var tokenRequests, creates, updates atomic.Int32
	cardData := map[string]any{"cardParamMap": map[string]any{"title": "监控"}}
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != tokenPath && r.Header.Get(accessTokenName) != testToken {
			t.Error("card request did not include the application token")
		}
		switch r.URL.Path {
		case tokenPath:
			tokenRequests.Add(1)
			if r.Header.Get(accessTokenName) != "" || r.URL.RawQuery != "" {
				t.Error("token request included a token header or URL parameters")
			}
			decodeRequest(t, r, http.MethodPost, map[string]any{"appKey": testClientID, "appSecret": testClientSecret})
			fmt.Fprint(w, tokenResponse)
		case cardPath + "/createAndDeliver":
			creates.Add(1)
			decodeRequest(t, r, http.MethodPost, map[string]any{
				"outTrackId": testTrackingID, "cardTemplateId": testTemplateID, "cardData": cardData,
				"openSpaceId":             "dtv1.card//IM_GROUP." + testGroupID,
				"imGroupOpenSpaceModel":   map[string]any{"supportForward": false},
				"imGroupOpenDeliverModel": map[string]any{"robotCode": testClientID},
			})
			fmt.Fprint(w, deliverResponse)
		case cardPath:
			updates.Add(1)
			decodeRequest(t, r, http.MethodPut, map[string]any{
				"outTrackId": testTrackingID, "cardData": cardData,
				"cardUpdateOptions": map[string]any{"updateCardDataByKey": true},
			})
			fmt.Fprint(w, `{"success":true,"result":true}`)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	ctx := context.Background()
	if err := client.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if creates.Load() != 0 || updates.Load() != 0 {
		t.Fatal("credential check made a card request")
	}
	for _, create := range []bool{true, false} {
		if err := client.Send(ctx, create, testGroupID, testTemplateID, testTrackingID, map[string]string{"title": "监控"}); err != nil {
			t.Fatal(err)
		}
	}
	if tokenRequests.Load() != 1 || creates.Load() != 1 || updates.Load() != 1 {
		t.Fatalf("request counts: token=%d create=%d update=%d", tokenRequests.Load(), creates.Load(), updates.Load())
	}
}

func TestRejectedTokenRetriesSameCardOnce(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		response string
	}{
		{"401", http.StatusUnauthorized, "not JSON"},
		{"documented code", http.StatusBadRequest, `{"code":"InvalidAuthentication"}`},
		{"HTTP 200 business error", http.StatusOK, `{"errcode":40014}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var tokens, attempts atomic.Int32
			var initialBody string
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case tokenPath:
					fmt.Fprintf(w, `{"accessToken":"example-token-%d","expireIn":7200}`, tokens.Add(1))
				case cardPath + "/createAndDeliver":
					n := attempts.Add(1)
					if token := r.Header.Get(accessTokenName); token != fmt.Sprintf("example-token-%d", n) {
						t.Errorf("card request %d used the wrong token", n)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error("could not read request")
					}
					if n == 1 {
						initialBody = string(body)
					} else if string(body) != initialBody {
						t.Error("retried card payload changed")
					}
					w.WriteHeader(test.status)
					fmt.Fprint(w, test.response)
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
			})
			err := client.Send(context.Background(), true, testGroupID, testTemplateID, testTrackingID, nil)
			if !errors.Is(err, ErrAuthentication) || tokens.Load() != 2 || attempts.Load() != 2 {
				t.Fatalf("got error %v with %d tokens and %d attempts", err, tokens.Load(), attempts.Load())
			}
		})
	}
}

func TestRejectsUnconfirmedCardOperations(t *testing.T) {
	for _, test := range []struct {
		name     string
		method   string
		status   int
		response string
		want     error
	}{
		{"existing card", http.MethodPost, 400, `{"code":"param.cardAlreadyExist","message":"sensitive"}`, ErrCardAlreadyExists},
		{"existing card in HTTP 200", http.MethodPost, 200, `{"code":"param.cardAlreadyExist"}`, ErrCardAlreadyExists},
		{"wrong tracking ID", http.MethodPost, 200, strings.Replace(deliverResponse, testTrackingID, "wrong-tracking", 1), ErrDeliveryUnconfirmed},
		{"wrong group", http.MethodPost, 200, strings.Replace(deliverResponse, testGroupID, "wrong-group", 1), ErrDeliveryUnconfirmed},
		{"prefixed space ID", http.MethodPost, 200, strings.Replace(deliverResponse, testGroupID, "IM_GROUP."+testGroupID, 1), ErrDeliveryUnconfirmed},
		{"string success instead of boolean", http.MethodPost, 200, strings.Replace(deliverResponse, `"success":true`, `"success":"success"`, 1), ErrDeliveryUnconfirmed},
		{"failed delivery", http.MethodPost, 200, `{"success":true,"result":{"outTrackId":"example-tracking","deliverResults":[{"spaceType":"IM_GROUP","spaceId":"cid-example+3=","success":false,"errorMsg":"sensitive"}]}}`, ErrDeliveryUnconfirmed},
		{"missing delivery results", http.MethodPost, 200, `{"success":true,"result":{"outTrackId":"example-tracking"}}`, ErrDeliveryUnconfirmed},
		{"unknown business code", http.MethodPost, 200, `{"code":"sensitive","message":"sensitive","success":true}`, ErrDeliveryUnconfirmed},
		{"non-JSON result", http.MethodPost, 200, "sensitive", ErrDeliveryUnconfirmed},
		{"ambiguous upstream error", http.MethodPost, 502, "sensitive", ErrDeliveryUnconfirmed},
		{"missing instance on update", http.MethodPut, 400, `{"code":"param.cardNotExist"}`, ErrCardNotFound},
		{"negative update result", http.MethodPut, 200, `{"success":true,"result":false}`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var cardRequests atomic.Int32
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tokenPath {
					fmt.Fprint(w, tokenResponse)
					return
				}
				cardRequests.Add(1)
				if r.Method != test.method {
					t.Errorf("unexpected method %s", r.Method)
				}
				w.WriteHeader(test.status)
				fmt.Fprint(w, test.response)
			})
			err := client.Send(context.Background(), test.method == http.MethodPost, testGroupID, testTemplateID, testTrackingID, nil)
			if err == nil || (test.want != nil && !errors.Is(err, test.want)) {
				t.Fatalf("expected %v, got %v", test.want, err)
			}
			if strings.Contains(err.Error(), "sensitive") || cardRequests.Load() != 1 {
				t.Fatalf("unsafe error or extra request: %v, %d card requests", err, cardRequests.Load())
			}
			if test.method == http.MethodPost && !errors.Is(err, ErrDeliveryUnconfirmed) {
				t.Fatalf("unconfirmed delivery went unrecognized: %v", err)
			}
		})
	}
}

func TestAcceptsCaseInsensitiveFieldNameAndSpaceType(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == tokenPath {
			fmt.Fprint(w, tokenResponse)
			return
		}
		response := strings.NewReplacer("outTrackId", "outTrackID", "IM_GROUP", "im_group").Replace(deliverResponse)
		fmt.Fprint(w, response)
	})
	if err := client.Send(context.Background(), true, testGroupID, testTemplateID, testTrackingID, nil); err != nil {
		t.Fatal(err)
	}
}

func TestTokenFailureIsAuthenticationError(t *testing.T) {
	for _, response := range []string{
		`{"code":"invalidClientIdOrSecret","message":"sensitive"}`,
		`{"accessToken":"sensitive"}`,
		"sensitive",
	} {
		client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, response)
		})
		err := client.Check(context.Background())
		if !errors.Is(err, ErrAuthentication) || strings.Contains(err.Error(), "sensitive") {
			t.Fatalf("expected a safe authentication error, got %v", err)
		}
	}
}

func TestRejectsRedirects(t *testing.T) {
	for _, step := range []string{"token", "card"} {
		t.Run(step, func(t *testing.T) {
			redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				t.Error("HTTP request followed a redirect")
			}))
			t.Cleanup(redirectTarget.Close)
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if step == "card" && r.URL.Path == tokenPath {
					fmt.Fprint(w, tokenResponse)
					return
				}
				http.Redirect(w, r, redirectTarget.URL+"/sensitive", http.StatusTemporaryRedirect)
			})
			err := client.Send(context.Background(), true, testGroupID, testTemplateID, testTrackingID, nil)
			if err == nil || !strings.Contains(err.Error(), "redirect") || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("expected safe redirect error, got %v", err)
			}
		})
	}
}

func TestConcurrentCheckAndExpiration(t *testing.T) {
	var tokenRequests atomic.Int32
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		tokenRequests.Add(1)
		fmt.Fprint(w, tokenResponse)
	})
	var checks sync.WaitGroup
	for range 12 {
		checks.Go(func() {
			if err := client.Check(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	checks.Wait()
	if tokenRequests.Load() != 1 {
		t.Fatalf("expected one request for concurrent checks, got %d", tokenRequests.Load())
	}
	client.token.refreshAfter = time.Now().Add(-time.Second)
	if err := client.Check(context.Background()); err != nil || tokenRequests.Load() != 2 {
		t.Fatalf("expired token was not refreshed: %v (%d token requests)", err, tokenRequests.Load())
	}
}

func TestCheckCancellationWhileTokenRefreshIsInFlight(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		fmt.Fprint(w, tokenResponse)
	})
	defer close(release)
	first := make(chan error, 1)
	go func() { first <- client.Check(context.Background()) }()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := client.Check(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded while waiting for the cached token, got %v", err)
	}
}

func TestInvalidCardInputBeforeAuthentication(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid card input made an HTTP request to %s", r.URL.Path)
	})
	if err := client.Send(context.Background(), true, "cid-first;im_group.cid-second", testTemplateID, testTrackingID, nil); err == nil {
		t.Fatal("multi-group ID accepted")
	}
	if err := client.Send(context.Background(), true, testGroupID, testTemplateID, testTrackingID, map[string]string{
		"title": strings.Repeat("字", 342),
	}); err == nil {
		t.Fatal("oversized value accepted")
	}
}
